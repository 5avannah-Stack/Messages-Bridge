package signalbridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.mau.fi/mautrix-signal/pkg/signalmeow"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/protobuf/backuppb"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/protobuf/signalpb"
	"google.golang.org/protobuf/proto"
)

// ErrMediaGone means Signal's servers no longer have the file. They keep one for 45 days, and no device can be asked for
// it again.
var ErrMediaGone = errors.New("gone")

// source is what it takes to fetch an attachment later: Signal's pointer to it, with its key, and for a message from the
// archive that names no digest of the sealed file, the hash of the file itself. The app keeps it with the message.
type source struct {
	Pointer   []byte `json:"pointer"`
	PlainHash []byte `json:"plainHash,omitempty"`
}

// sourceOf packs an attachment's pointer, or returns "" when there is none or the file was never on Signal's servers.
func sourceOf(a *signalpb.AttachmentPointer, plainHash []byte) string {
	if a == nil || len(a.Key) == 0 || (a.GetCdnId() == 0 && a.GetCdnKey() == "") {
		return ""
	}
	a = proto.CloneOf(a)
	a.Thumbnail, a.Caption, a.BlurHash = nil, nil, nil
	pointer, err := proto.Marshal(a)
	if err != nil {
		return ""
	}
	data, err := json.Marshal(source{Pointer: pointer, PlainHash: plainHash})
	if err != nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(data)
}

// archivedSource is sourceOf for a file named in the archive.
func archivedSource(p *backuppb.FilePointer) string {
	at := p.GetLocatorInfo()
	if at.GetTransitCdnKey() == "" {
		return ""
	}
	return sourceOf(&signalpb.AttachmentPointer{
		AttachmentIdentifier: &signalpb.AttachmentPointer_CdnKey{CdnKey: at.GetTransitCdnKey()},
		CdnNumber:            at.TransitCdnNumber,
		Key:                  at.GetKey(),
		Digest:               at.GetEncryptedDigest(),
		Size:                 proto.Uint32(at.GetSize()),
	}, at.GetPlaintextHash())
}

// FetchMedia fetches the media of message id, which came without it, from what its message's Source says, and returns
// the saved file. It blocks for as long as that takes.
func (b *Bridge) FetchMedia(_, id, mime, from string) (string, error) {
	data, err := base64.StdEncoding.DecodeString(from)
	if err != nil {
		return "", errors.New("bad source")
	}
	var src source
	var a signalpb.AttachmentPointer
	if json.Unmarshal(data, &src) != nil || proto.Unmarshal(src.Pointer, &a) != nil || len(a.Key) == 0 {
		return "", errors.New("bad source")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	body, err := download(ctx, &a, src.PlainHash)
	if errors.Is(err, signalmeow.ErrAttachmentNotFound) {
		return "", ErrMediaGone
	}
	if err != nil {
		return "", err
	}
	return b.saveMedia(id, mime, body)
}

// saveMedia writes a message's media to the media folder and returns where.
func (b *Bridge) saveMedia(id, mime string, data []byte) (string, error) {
	// Ids hold a UUID, | and digits; the name is cleaned anyway since part of it comes off the network.
	name := strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == '.' || r == '|' {
			return '_'
		}
		return r
	}, id) + extension(mime)
	path := filepath.Join(b.mediaDir, name)
	return path, os.WriteFile(path, data, 0o600)
}
