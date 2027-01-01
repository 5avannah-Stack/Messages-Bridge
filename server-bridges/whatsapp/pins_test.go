package connector

import (
	"context"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"

	"go.mau.fi/mautrix-whatsapp/pkg/msgconv"
	"go.mau.fi/mautrix-whatsapp/pkg/waid"
)

// What an app asks for goes to WhatsApp as makePin's message, and comes into the chat as the same pin.
func TestPins(t *testing.T) {
	me := types.NewJID("100000000000001", types.HiddenUserServer)
	them := types.NewJID("100000000000002", types.HiddenUserServer)
	group := types.NewJID("120000000000000003", types.GroupServer)
	device := &store.Device{ID: &types.JID{User: "10000000001", Server: types.DefaultUserServer}, LID: me, LIDs: store.NoopDevice.LIDs}
	client := whatsmeow.NewClient(device, nil)
	wa := &WhatsAppClient{Client: client, JID: *device.ID, LID: me}
	conv := &msgconv.MessageConverter{}
	now := time.UnixMilli(1700000000000)

	for _, test := range []struct {
		name         string
		chat, sender types.JID
	}{
		{"their message", them, them},
		{"my message", them, me},
		{"someone's message in a group", group, them},
		{"my message in a group", group, me},
	} {
		t.Run(test.name, func(t *testing.T) {
			portal := &bridgev2.Portal{Portal: &database.Portal{Metadata: &waid.PortalMetadata{}}}
			portal.ID = waid.MakePortalID(test.chat)
			info := &types.MessageInfo{Timestamp: now, MessageSource: types.MessageSource{Chat: test.chat, Sender: me, IsFromMe: true}}
			target := &waid.ParsedMessageID{Chat: test.chat, Sender: test.sender, ID: "TARGET"}
			show := func(msg *waE2E.Message) map[string]any {
				t.Helper()
				converted := conv.ToMatrix(context.Background(), portal, client, nil, msg, msg, info, false, false, nil)
				if converted.ReplyTo == nil || converted.ReplyTo.MessageID != target.String() {
					t.Errorf("points at %v, want %s", converted.ReplyTo, target.String())
				}
				return converted.Parts[0].Extra[msgconv.PinField].(map[string]any)
			}

			pin := wa.makePin(target, true, 24*time.Hour, now)
			if got := show(pin); got["on"] != true || got["until"] != now.Add(24*time.Hour).UnixMilli() {
				t.Errorf("pin came in as %v", got)
			}
			pin.MessageContextInfo = nil
			if got := show(pin); got["until"] != now.Add(30*24*time.Hour).UnixMilli() {
				t.Errorf("pin without a length came in as %v", got)
			}
			unpin := wa.makePin(target, false, 24*time.Hour, now)
			if got := show(unpin); got["on"] != false || got["until"] != nil {
				t.Errorf("unpin came in as %v", got)
			}
			if unpin.GetMessageContextInfo().GetMessageAddOnDurationInSecs() != 0 {
				t.Error("unpin has a length")
			}
		})
	}
}

func TestParsePinRequest(t *testing.T) {
	const day = 24 * time.Hour
	for _, test := range []struct {
		name     string
		raw      map[string]any
		on       bool
		duration time.Duration
		bad      bool
	}{
		{"a day", map[string]any{"message": "$a", "on": true, "seconds": 86400.0}, true, day, false},
		{"30 days", map[string]any{"message": "$a", "on": true, "seconds": 2592000.0}, true, 30 * day, false},
		{"no length", map[string]any{"message": "$a", "on": true}, true, 7 * day, false},
		{"a length WhatsApp doesn't have", map[string]any{"message": "$a", "on": true, "seconds": 60.0}, true, 7 * day, false},
		{"unpin", map[string]any{"message": "$a", "on": false}, false, 7 * day, false},
		{"no message", map[string]any{"on": true}, false, 0, true},
		{"neither on nor off", map[string]any{"message": "$a", "on": "yes"}, false, 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			message, on, duration, err := parsePinRequest(test.raw)
			if (err != nil) != test.bad {
				t.Fatalf("got error %v", err)
			}
			if !test.bad && (message != "$a" || on != test.on || duration != test.duration) {
				t.Errorf("got %s, %t, %s", message, on, duration)
			}
		})
	}
}
