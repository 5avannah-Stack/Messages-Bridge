package connector

import (
	"context"
	"testing"

	"github.com/rs/zerolog"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	"maunium.net/go/mautrix/bridgev2"
)

func copyOf(assocType waE2E.MessageAssociation_AssociationType, content *waE2E.Message) *waE2E.Message {
	return &waE2E.Message{
		AssociatedChildMessage: &waE2E.FutureProofMessage{Message: content},
		MessageContextInfo: &waE2E.MessageContextInfo{
			MessageAssociation: &waE2E.MessageAssociation{
				AssociationType:  assocType.Enum(),
				ParentMessageKey: &waCommon.MessageKey{ID: proto.String("PARENT")},
			},
		},
	}
}

func editTo(content *waE2E.Message) *waE2E.Message {
	return &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type:          waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
		Key:           &waCommon.MessageKey{ID: proto.String("PARENT")},
		EditedMessage: content,
	}}
}

func TestIsRedundantMediaCopy(t *testing.T) {
	const hevc = waE2E.MessageAssociation_HEVC_VIDEO_DUAL_UPLOAD
	const hdVideo = waE2E.MessageAssociation_HD_VIDEO_DUAL_UPLOAD
	const hdImage = waE2E.MessageAssociation_HD_IMAGE_DUAL_UPLOAD
	video := &waE2E.Message{VideoMessage: &waE2E.VideoMessage{Mimetype: proto.String("video/mp4")}}
	image := &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Mimetype: proto.String("image/jpeg")}}
	empty := &waE2E.Message{MessageContextInfo: &waE2E.MessageContextInfo{}}

	for _, test := range []struct {
		name      string
		message   *waE2E.Message
		redundant bool
	}{
		{"HEVC copy of a video", copyOf(hevc, video), true},
		{"HD video without content", copyOf(hdVideo, empty), true},
		{"HD image without content", copyOf(hdImage, empty), true},
		{"HD edit without content", copyOf(hdVideo, editTo(empty)), true},
		{"HD video", copyOf(hdVideo, video), false},
		{"HD image", copyOf(hdImage, image), false},
		{"HD edit", copyOf(hdImage, editTo(image)), false},
		{"plain video", video, false},
		{"plain message without content", empty, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := isRedundantMediaCopy(test.message); got != test.redundant {
				t.Errorf("got %t, want %t", got, test.redundant)
			}
			if !test.redundant {
				return
			}
			// The client has no bridge behind it, so this panics if the message gets as far as being bridged.
			wa := &WhatsAppClient{
				UserLogin: &bridgev2.UserLogin{Log: zerolog.Nop()},
				Client:    whatsmeow.NewClient(&store.Device{}, nil),
			}
			chat := types.NewJID("100000000000001", types.HiddenUserServer)
			if !wa.handleWAMessage(context.Background(), &events.Message{
				Info:    types.MessageInfo{ID: "COPY", MessageSource: types.MessageSource{Chat: chat, Sender: chat}},
				Message: test.message,
			}) {
				t.Error("live message wasn't acknowledged")
			}
			history, err := wa.convertHistorySyncMessages(context.Background(), nil, chat, []*waWeb.WebMessageInfo{{
				Key:              &waCommon.MessageKey{ID: proto.String("COPY"), RemoteJID: proto.String(chat.String()), FromMe: proto.Bool(false)},
				Message:          test.message,
				MessageTimestamp: proto.Uint64(1700000000),
			}}, true, false, 0)
			if err != nil {
				t.Error(err)
			} else if len(history.Messages) != 0 {
				t.Error("message from history sync wasn't ignored")
			}
		})
	}
}
