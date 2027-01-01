package igconnector

// Pinned messages, both ways (../README.md, Pinned messages). This file is ours, not upstream's.
//
// In: Instagram's event becomes the line "Pinned a message", a reply to the message, with pinField. Instagram doesn't say
// who pinned it, so the bridge's bot writes the line, unless it was asked for here.
// Out: an app asks for a pin with a PinRequest event, and the line comes only once Instagram has taken it.
//
// The line isn't a message of Instagram's, so it never goes into the bridge's database: read receipts and backfill take
// the last message from there and would give Instagram an ID it doesn't know.

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/ptr"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/matrix"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/methods"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

// pinField is what the line says to whoever keeps the room's pins: { "on": true }.
const pinField = "cz.teous.pin"

// PinRequest is the room event an app sends: { "message": "$id", "on": true }. Instagram's pins have no end.
var PinRequest = event.Type{Type: pinField, Class: event.MessageEventType}

const (
	pinSendTimeout = time.Minute
	// Instagram tells of a pin made here as of any other, before or after its answer.
	ownPinMemory = 5 * time.Minute
)

// pinLine is one pin or unpin on its way into the chat.
type pinLine struct {
	message string
	on      bool
	mine    bool
	// The Matrix transaction ID: Synapse takes a line only once, however often it's sent.
	txnID string
}

type ownPin struct {
	login   networkid.UserLoginID
	message string
}

// ownPins remembers the last line of each message pinned or unpinned from here, so Instagram's event for it gives the
// same line.
type ownPins struct {
	lock  sync.Mutex
	lines map[ownPin]pinLine
}

func (own *ownPins) add(login networkid.UserLoginID, line pinLine) {
	own.lock.Lock()
	defer own.lock.Unlock()
	if own.lines == nil {
		own.lines = make(map[ownPin]pinLine)
	}
	pin := ownPin{login, line.message}
	own.lines[pin] = line
	time.AfterFunc(ownPinMemory, func() {
		own.lock.Lock()
		defer own.lock.Unlock()
		if own.lines[pin] == line {
			delete(own.lines, pin)
		}
	})
}

// find gives the line of a change made from here. The opposite change ends it: whatever comes after is a new pin.
func (own *ownPins) find(login networkid.UserLoginID, message string, on bool) (pinLine, bool) {
	own.lock.Lock()
	defer own.lock.Unlock()
	pin := ownPin{login, message}
	line, ok := own.lines[pin]
	if ok && line.on != on {
		delete(own.lines, pin)
		return pinLine{}, false
	}
	return line, ok
}

func (ic *IGClient) handlePinMessages(key networkid.PortalKey, seqID int64, evt *slidetypes.PinMessageEvent) bridgev2.EventHandlingResult {
	res := bridgev2.EventHandlingResultIgnored
	// The unpins first: a fourth pin takes the oldest one's place.
	for _, line := range ic.pinLines(seqID, evt) {
		if res = ic.showPin(key, line); !res.Success {
			return res
		}
	}
	return res
}

func (ic *IGClient) pinLines(seqID int64, evt *slidetypes.PinMessageEvent) []pinLine {
	lines := make([]pinLine, 0, len(evt.UnpinnedMessages)+len(evt.PinnedMessages))
	add := func(messages []string, on bool) {
		for _, message := range messages {
			line, mine := ic.Main.ownPins.find(ic.UserLogin.ID, message, on)
			if !mine {
				line = pinLine{message: message, on: on, txnID: fmt.Sprintf("pin_%s_%d_%s_%t", ic.UserLogin.ID, seqID, message, on)}
			}
			lines = append(lines, line)
		}
	}
	add(evt.UnpinnedMessages, false)
	add(evt.PinnedMessages, true)
	return lines
}

// showPin writes the line in the chat's own queue, so it comes after the message it points at.
func (ic *IGClient) showPin(key networkid.PortalKey, line pinLine) bridgev2.EventHandlingResult {
	var sender bridgev2.EventSender
	if line.mine {
		sender = ic.selfEventSender()
	}
	now := time.Now()
	return ic.UserLogin.QueueRemoteEvent(&simplevent.Message[pinLine]{
		EventMeta: simplevent.EventMeta{
			Type:      bridgev2.RemoteEventMessage,
			PortalKey: key,
			Sender:    sender,
			Timestamp: now,
		},
		ID:   networkid.MessageID(line.txnID),
		Data: line,
		ConvertMessageFunc: func(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, line pinLine) (*bridgev2.ConvertedMessage, error) {
			if err := writePin(ctx, portal, intent, line, now); err != nil {
				zerolog.Ctx(ctx).Err(err).Bool("pinned", line.on).Msg("Failed to show pin")
			}
			return nil, bridgev2.ErrIgnoringRemoteEvent
		},
	})
}

func writePin(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, line pinLine, at time.Time) error {
	target, err := portal.Bridge.DB.Message.GetFirstPartByID(ctx, portal.Receiver, metaid.MakeFBMessageID(line.message))
	if err != nil {
		return fmt.Errorf("failed to get message: %w", err)
	} else if target == nil || target.Room != portal.PortalKey || target.HasFakeMXID() {
		return errors.New("the message isn't in the chat")
	}
	body := "Pinned a message"
	if !line.on {
		body = "Unpinned a message"
	}
	_, err = intent.SendMessage(ctx, portal.MXID, event.EventMessage, &event.Content{
		Parsed: &event.MessageEventContent{
			MsgType:   event.MsgNotice,
			Body:      body,
			Mentions:  &event.Mentions{},
			RelatesTo: (&event.RelatesTo{}).SetReplyTo(target.MXID),
		},
		Raw: map[string]any{pinField: map[string]any{"on": line.on}},
	}, &bridgev2.MatrixSendExtra{TransactionID: line.txnID, Timestamp: at})
	return err
}

func (ic *IGConnector) listenForPins() {
	ic.Bridge.Matrix.(*matrix.Connector).EventProcessor.On(PinRequest, func(_ context.Context, evt *event.Event) {
		// The processor handles one event at a time, and a pin mustn't hold up the messages after it.
		go func() {
			log := ic.Bridge.Log.With().Str("action", "send pin").Stringer("event_id", evt.ID).Logger()
			ctx, cancel := context.WithTimeout(log.WithContext(ic.Bridge.BackgroundCtx), pinSendTimeout)
			defer cancel()
			if err := ic.sendPin(ctx, evt); err != nil {
				log.Err(err).Msg("Failed to send pin")
			}
		}()
	})
}

func (ic *IGConnector) sendPin(ctx context.Context, evt *event.Event) error {
	message, on, err := parsePinRequest(evt.Content.Raw)
	if err != nil {
		return err
	}
	portal, err := ic.Bridge.GetPortalByMXID(ctx, evt.RoomID)
	if err != nil {
		return fmt.Errorf("failed to get chat: %w", err)
	} else if portal == nil {
		return errors.New("not a bridged chat")
	}
	user, err := ic.Bridge.GetExistingUserByMXID(ctx, evt.Sender)
	if err != nil {
		return fmt.Errorf("failed to get user: %w", err)
	} else if user == nil {
		return errors.New("the sender has no Instagram here")
	}
	login, _, err := portal.FindPreferredLogin(ctx, user, false)
	if err != nil {
		return fmt.Errorf("failed to find account: %w", err)
	}
	target, err := ic.Bridge.DB.Message.GetPartByMXID(ctx, message)
	if err != nil {
		return fmt.Errorf("failed to get message: %w", err)
	} else if target == nil || target.Room != portal.PortalKey {
		return errors.New("no such message in this chat")
	}
	parsed, ok := metaid.ParseMessageID(target.ID).(metaid.ParsedFBMessageID)
	if !ok {
		return errors.New("not a message Instagram knows")
	}
	return login.Client.(*IGClient).sendPin(ctx, portal, parsed.ID, on)
}

func (ic *IGClient) sendPin(ctx context.Context, portal *bridgev2.Portal, message string, on bool) error {
	if ic.LoginMeta.Cookies == nil {
		return bridgev2.ErrNotLoggedIn
	}
	meta, err := ic.ensureIGID(ctx, portal)
	if err != nil {
		return err
	}
	line := pinLine{message: message, on: on, mine: true, txnID: "pin_" + strconv.FormatInt(methods.GenerateEpochID(), 10)}
	ic.Main.ownPins.add(ic.UserLogin.ID, line)
	req := &slidetypes.PinMessageRequest{ThreadID: meta.IGID, MessageID: message}
	if on {
		// A chat has three pins at most; a fourth takes the oldest one's place, as in WhatsApp.
		req.ShouldReplaceOldestPin = ptr.Ptr(true)
		_, err = ic.Client.PinMessage(ctx, req)
	} else {
		_, err = ic.Client.UnpinMessage(ctx, req)
	}
	if err != nil {
		return fmt.Errorf("failed to send: %w", err)
	}
	if res := ic.showPin(portal.PortalKey, line); !res.Success {
		return fmt.Errorf("sent, but failed to show it in the chat: %w", res.Error)
	}
	return nil
}

func parsePinRequest(raw map[string]any) (message id.EventID, on bool, err error) {
	target, _ := raw["message"].(string)
	on, isBool := raw["on"].(bool)
	if target == "" || !isBool {
		return "", false, errors.New("not a pin request")
	}
	return id.EventID(target), on, nil
}
