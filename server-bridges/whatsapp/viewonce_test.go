package connector

import (
	"context"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/mautrix-whatsapp/pkg/msgconv"
	"go.mau.fi/mautrix-whatsapp/pkg/waid"
)

type fakeMatrix struct{ bridgev2.MatrixConnector }

func (fakeMatrix) GenerateContentURI(context.Context, networkid.MediaID) (id.ContentURIString, error) {
	return "mxc://example.test/media", nil
}

// WhatsApp says view-once in the photo or video itself, or in what it's wrapped in.
func TestViewOnce(t *testing.T) {
	them := types.NewJID("100000000000002", types.HiddenUserServer)
	client := whatsmeow.NewClient(&store.Device{LIDs: store.NoopDevice.LIDs}, nil)
	portal := &bridgev2.Portal{Portal: &database.Portal{Metadata: &waid.PortalMetadata{}}, Bridge: &bridgev2.Bridge{Matrix: fakeMatrix{}}}
	portal.ID = waid.MakePortalID(them)
	info := &types.MessageInfo{ID: "PHOTO", Timestamp: time.UnixMilli(1700000000000), MessageSource: types.MessageSource{Chat: them, Sender: them}}
	conv := &msgconv.MessageConverter{DirectMedia: true}

	for _, test := range []struct {
		name                 string
		inMessage, inWrapper bool
	}{{"ordinary", false, false}, {"in the message", true, false}, {"in the wrapper", false, true}} {
		for kind, msg := range map[event.MessageType]*waE2E.Message{
			event.MsgImage: {ImageMessage: &waE2E.ImageMessage{Mimetype: proto.String("image/jpeg"), DirectPath: proto.String("/made-up"), ViewOnce: proto.Bool(test.inMessage)}},
			event.MsgVideo: {VideoMessage: &waE2E.VideoMessage{Mimetype: proto.String("video/mp4"), DirectPath: proto.String("/made-up"), ViewOnce: proto.Bool(test.inMessage)}},
		} {
			got := conv.ToMatrix(context.Background(), portal, client, nil, msg, msg, info, test.inWrapper, false, nil).Parts[0].Content
			if got.MsgType != kind || (got.BeeperViewLimited != nil) != (test.inMessage || test.inWrapper) {
				t.Errorf("%s came as %s with the mark %v", test.name, got.MsgType, got.BeeperViewLimited)
			}
		}
	}
}
