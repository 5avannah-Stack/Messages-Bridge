package igconv

import (
	"context"
	"testing"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
)

type fakeMatrix struct{ bridgev2.MatrixConnector }

func (fakeMatrix) GenerateContentURI(context.Context, networkid.MediaID) (id.ContentURIString, error) {
	return "mxc://example.test/media", nil
}

// The apps never save a photo or video by themselves when it carries com.beeper.view_limited.
func TestViewLimited(t *testing.T) {
	portal := &bridgev2.Portal{Portal: &database.Portal{}, Bridge: &bridgev2.Bridge{Matrix: fakeMatrix{}}}
	login := &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "1"}}
	mc := &MessageConverter{DirectMedia: true}
	file := &slidetypes.Attachment{AttachmentCDNURL: "https://example.test/file.jpg"}
	for mode, want := range map[slidetypes.RavenViewMode]int{
		slidetypes.RavenViewModeViewOnce:   1,
		slidetypes.RavenViewModeViewTwice:  2,
		slidetypes.RavenViewModeKeepInChat: 0,
	} {
		for kind, content := range map[event.MessageType]slidetypes.MessageContent{
			event.MsgImage: &slidetypes.MessageContentRavenImage{ViewMode: mode, Attachment: file},
			event.MsgVideo: &slidetypes.MessageContentRavenVideo{ViewMode: mode, Attachment: file},
		} {
			msg := &slidetypes.Message{}
			msg.Content.Content = content
			got := mc.ToMatrix(context.Background(), portal, nil, login, nil, "fb:mid.a", msg, false).Parts[0].Content
			count := 0
			if got.BeeperViewLimited != nil {
				count = got.BeeperViewLimited.Count
			}
			if got.MsgType != kind || count != want {
				t.Errorf("mode %d came as %s with %d views, want %s with %d", mode, got.MsgType, count, kind, want)
			}
		}
	}
}
