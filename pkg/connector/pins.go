package connector

// Pinned messages, both ways (../README.md, Pinned messages). This file is ours, not upstream's.
//
// In: convertPinInChatMessage's notice carries PinField, with the time the pin ends, which upstream leaves out.
// Out: an app asks for a pin with a PinRequest event. Once WhatsApp has taken it, it comes into the chat the way a pin
// made on the phone does, as the same notice, so there is one way in and a refused pin never shows as pinned.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/matrix"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/mautrix-whatsapp/pkg/msgconv"
	"go.mau.fi/mautrix-whatsapp/pkg/waid"
)

// PinRequest is the room event an app sends: { "message": "$id", "on": true, "seconds": 604800 }.
var PinRequest = event.Type{Type: msgconv.PinField, Class: event.MessageEventType}

const pinSendTimeout = time.Minute

func (wa *WhatsAppConnector) listenForPins() {
	wa.Bridge.Matrix.(*matrix.Connector).EventProcessor.On(PinRequest, func(_ context.Context, evt *event.Event) {
		// The processor handles one event at a time, and a pin mustn't hold up the messages after it.
		go func() {
			log := wa.Bridge.Log.With().Str("action", "send pin").Stringer("event_id", evt.ID).Logger()
			ctx, cancel := context.WithTimeout(log.WithContext(wa.Bridge.BackgroundCtx), pinSendTimeout)
			defer cancel()
			if err := wa.sendPin(ctx, evt); err != nil {
				log.Err(err).Msg("Failed to send pin")
			}
		}()
	})
}

func (wa *WhatsAppConnector) sendPin(ctx context.Context, evt *event.Event) error {
	message, on, duration, err := parsePinRequest(evt.Content.Raw)
	if err != nil {
		return err
	}
	portal, err := wa.Bridge.GetPortalByMXID(ctx, evt.RoomID)
	if err != nil {
		return fmt.Errorf("failed to get chat: %w", err)
	} else if portal == nil {
		return errors.New("not a bridged chat")
	}
	user, err := wa.Bridge.GetExistingUserByMXID(ctx, evt.Sender)
	if err != nil {
		return fmt.Errorf("failed to get user: %w", err)
	} else if user == nil {
		return errors.New("the sender has no WhatsApp here")
	}
	login, _, err := portal.FindPreferredLogin(ctx, user, false)
	if err != nil {
		return fmt.Errorf("failed to find account: %w", err)
	}
	// Whoever may change a group's name in WhatsApp may pin in it: both are its "edit group settings".
	levels, err := wa.Bridge.Matrix.GetPowerLevels(ctx, evt.RoomID)
	if err != nil {
		return fmt.Errorf("failed to get power levels: %w", err)
	} else if portal.RoomType != database.RoomTypeDM && levels.GetUserLevel(evt.Sender) < levels.GetEventLevel(event.StateRoomName) {
		return errors.New("only the group's admins may pin")
	}
	target, err := wa.Bridge.DB.Message.GetPartByMXID(ctx, message)
	if err != nil {
		return fmt.Errorf("failed to get message: %w", err)
	} else if target == nil || target.Room != portal.PortalKey {
		return errors.New("no such message in this chat")
	}
	parsed, err := waid.ParseMessageID(target.ID)
	if err != nil {
		return fmt.Errorf("failed to parse message ID: %w", err)
	}
	return login.Client.(*WhatsAppClient).sendPin(ctx, portal, parsed, on, duration)
}

func (wa *WhatsAppClient) sendPin(ctx context.Context, portal *bridgev2.Portal, target *waid.ParsedMessageID, on bool, duration time.Duration) error {
	chat, err := waid.ParsePortalID(portal.ID)
	if err != nil {
		return fmt.Errorf("failed to parse chat ID: %w", err)
	}
	msg := wa.makePin(target, on, duration, time.Now())
	resp, err := wa.Client.SendMessage(ctx, chat, msg)
	if err != nil {
		return fmt.Errorf("failed to send: %w", err)
	}
	// In a chat that names people by LID, we are our LID too, as in the message's own ID.
	me := wa.GetStore().GetJID()
	if target.Sender.Server == types.HiddenUserServer {
		me = wa.GetStore().GetLID()
	}
	if !wa.handleWAMessage(ctx, &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: me, IsFromMe: true, IsGroup: chat.Server == types.GroupServer},
			ID:            resp.ID,
			Timestamp:     resp.Timestamp,
		},
		Message:    msg,
		RawMessage: msg,
	}) {
		return errors.New("sent, but failed to show it in the chat")
	}
	return nil
}

func (wa *WhatsAppClient) makePin(target *waid.ParsedMessageID, on bool, duration time.Duration, now time.Time) *waE2E.Message {
	kind := waE2E.PinInChatMessage_PIN_FOR_ALL
	if !on {
		kind, duration = waE2E.PinInChatMessage_UNPIN_FOR_ALL, 0
	}
	return &waE2E.Message{
		PinInChatMessage: &waE2E.PinInChatMessage{
			Key:               wa.messageIDToKey(target),
			Type:              kind.Enum(),
			SenderTimestampMS: proto.Int64(now.UnixMilli()),
		},
		MessageContextInfo: &waE2E.MessageContextInfo{
			MessageAddOnDurationInSecs: proto.Uint32(uint32(duration.Seconds())),
		},
	}
}

// parsePinRequest reads an app's request. WhatsApp knows three lengths; without one of them it's a week, its own default.
func parsePinRequest(raw map[string]any) (message id.EventID, on bool, duration time.Duration, err error) {
	target, _ := raw["message"].(string)
	on, isBool := raw["on"].(bool)
	if target == "" || !isBool {
		return "", false, 0, errors.New("not a pin request")
	}
	duration = 7 * 24 * time.Hour
	if seconds, _ := raw["seconds"].(float64); seconds == 86400 || seconds == 2592000 {
		duration = time.Duration(seconds) * time.Second
	}
	return id.EventID(target), on, duration, nil
}
