package igconnector

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"go.mau.fi/util/dbutil"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

func pinClient() *IGClient {
	return &IGClient{Main: &IGConnector{}, UserLogin: &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "1"}}}
}

// Instagram's event, as its socket sends it, gives one line for each pin and unpin.
func TestPinLines(t *testing.T) {
	ic := pinClient()
	event := func(raw string) []pinLine {
		t.Helper()
		var delta slidetypes.Delta
		if err := json.Unmarshal([]byte(raw), &delta); err != nil {
			t.Fatal(err)
		}
		return ic.pinLines(delta.UQSeqID, delta.Data.(*slidetypes.PinMessageEvent))
	}
	const pinned = `{"__typename":"SlideUQPPPinUnpinMessage","uq_seq_id":"7","thread_fbid":"2","pinned_messages":["mid.new"],"unpinned_messages":["mid.old"]}`
	const unpinned = `{"__typename":"SlideUQPPPinUnpinMessage","uq_seq_id":"8","thread_fbid":"2","pinned_messages":[],"unpinned_messages":["mid.new"]}`
	const again = `{"__typename":"SlideUQPPPinUnpinMessage","uq_seq_id":"9","thread_fbid":"2","pinned_messages":["mid.new"],"unpinned_messages":[]}`

	lines := event(pinned)
	if len(lines) != 2 || lines[0].message != "mid.old" || lines[0].on || lines[1].message != "mid.new" || !lines[1].on || lines[1].mine {
		t.Fatalf("got %+v", lines)
	}
	if lines[0].txnID == lines[1].txnID || event(pinned)[1] != lines[1] || event(again)[0].txnID == lines[1].txnID {
		t.Error("the same event has to give the same line, and another one a line of its own")
	}

	// A pin asked for here comes back as Instagram's event, until someone takes it off.
	own := pinLine{message: "mid.new", on: true, mine: true, txnID: "own"}
	ic.Main.ownPins.add(ic.UserLogin.ID, own)
	if got := event(pinned); got[1] != own || got[0].mine {
		t.Errorf("got %+v, want our own line", got)
	}
	if got := event(unpinned)[0]; got.on || got.mine {
		t.Errorf("got %+v for someone's unpin", got)
	}
	if got := event(again)[0]; got.mine {
		t.Errorf("got %+v for someone's new pin", got)
	}
}

type fakeIntent struct {
	bridgev2.MatrixAPI
	sent  []map[string]any
	extra *bridgev2.MatrixSendExtra
}

func (fake *fakeIntent) SendMessage(_ context.Context, _ id.RoomID, _ event.Type, content *event.Content, extra *bridgev2.MatrixSendExtra) (*mautrix.RespSendEvent, error) {
	raw, err := json.Marshal(content)
	if err != nil {
		return nil, err
	}
	var sent map[string]any
	if err = json.Unmarshal(raw, &sent); err != nil {
		return nil, err
	}
	fake.sent, fake.extra = append(fake.sent, sent), extra
	return &mautrix.RespSendEvent{EventID: "$line"}, nil
}

// The line is a reply to the message with our field, and leaves nothing in the bridge's database.
func TestWritePin(t *testing.T) {
	ctx := context.Background()
	raw, err := dbutil.NewWithDialect(":memory:?_foreign_keys=off", "sqlite3")
	if err != nil {
		t.Fatal(err)
	}
	raw.RawDB.SetMaxOpenConns(1)
	defer raw.Close()
	db := database.New("test", (&IGConnector{}).GetDBMetaTypes(), raw)
	if err = db.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	key := networkid.PortalKey{ID: "2", Receiver: "1"}
	at := time.UnixMilli(1700000000000)
	message := &database.Message{ID: metaid.MakeFBMessageID("mid.a"), Room: key, MXID: "$a", SenderID: "2", SenderMXID: "@instagram_2:example.test", Timestamp: at, Metadata: &metaid.MessageMetadata{}}
	if err = db.Message.Insert(ctx, message); err != nil {
		t.Fatal(err)
	}
	portal := &bridgev2.Portal{Portal: &database.Portal{PortalKey: key, MXID: "!chat:example.test"}, Bridge: &bridgev2.Bridge{DB: db}}

	for _, on := range []bool{true, false} {
		intent := &fakeIntent{}
		if err = writePin(ctx, portal, intent, pinLine{message: "mid.a", on: on, txnID: "txn"}, at); err != nil {
			t.Fatal(err)
		}
		sent := intent.sent[0]
		reply := sent["m.relates_to"].(map[string]any)["m.in_reply_to"].(map[string]any)["event_id"]
		if sent["msgtype"] != "m.notice" || reply != "$a" || sent[pinField].(map[string]any)["on"] != on || intent.extra.TransactionID != "txn" {
			t.Errorf("sent %v with %+v", sent, intent.extra)
		}
	}
	intent := &fakeIntent{}
	if err = writePin(ctx, portal, intent, pinLine{message: "mid.unknown", on: true}, at); err == nil || len(intent.sent) != 0 {
		t.Error("a message the chat doesn't have was shown as pinned")
	}
	if count, err := db.Message.CountMessagesInPortal(ctx, key); err != nil || count != 1 {
		t.Errorf("the database has %d messages, %v", count, err)
	}
}

func TestParsePinRequest(t *testing.T) {
	for _, test := range []struct {
		name string
		raw  map[string]any
		on   bool
		bad  bool
	}{
		{"pin, with a length Instagram doesn't have", map[string]any{"message": "$a", "on": true, "seconds": 86400.0}, true, false},
		{"unpin", map[string]any{"message": "$a", "on": false}, false, false},
		{"no message", map[string]any{"on": true}, false, true},
		{"neither on nor off", map[string]any{"message": "$a", "on": "yes"}, false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			message, on, err := parsePinRequest(test.raw)
			if (err != nil) != test.bad || !test.bad && (message != "$a" || on != test.on) {
				t.Errorf("got %s, %t, %v", message, on, err)
			}
		})
	}
}

// The apps read from the room's features whether a pin can go out.
func TestPinFeatures(t *testing.T) {
	for _, features := range []*event.RoomFeatures{igCaps, igCapsGroup, igCapsSelf} {
		if features.State[event.StatePinnedEvents.Type].Level <= 0 {
			t.Errorf("%s doesn't take pins", features.ID)
		}
	}
	if len(igCaps.State) != 1 || len(igCapsGroup.State) != 3 {
		t.Errorf("got %v and %v", igCaps.State, igCapsGroup.State)
	}
}
