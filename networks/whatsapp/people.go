package whatsapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"

	"cz.teous/messages-bridge/networks/internal/face"
)

// person is one of a group's people.
type person struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Phone string `json:"phone"`
	Admin bool   `json:"admin"`
	Me    bool   `json:"me"`
}

// People returns who is in a group, as a JSON array. It asks WhatsApp, so it needs a connection.
func (b *Bridge) People(chat string) (string, error) {
	jid, err := parseChat(chat)
	if err != nil {
		return "", err
	}
	if !b.IsPaired() {
		return "", ErrNotPaired
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	group, err := b.groupInfo(ctx, jid)
	if err != nil {
		return "", err
	}
	people := make([]person, 0, len(group.Participants))
	for _, p := range group.Participants {
		id := p.JID.ToNonAD()
		one := person{ID: id.String(), Name: b.nameOf(id), Phone: p.PhoneNumber.User, Admin: p.IsAdmin || p.IsSuperAdmin, Me: b.isMe(id) || b.isMe(p.PhoneNumber) || b.isMe(p.LID)}
		if one.Name == "" && !p.PhoneNumber.IsEmpty() {
			one.Name = b.nameOf(p.PhoneNumber.ToNonAD())
		}
		if one.Name == "" {
			one.Name = p.DisplayName
		}
		if one.Phone == "" {
			one.Phone = b.phoneOf(ctx, id)
		}
		people = append(people, one)
	}
	data, err := json.Marshal(people)
	return string(data), err
}

func (b *Bridge) isMe(jid types.JID) bool {
	if jid.IsEmpty() {
		return false
	}
	own, lid := b.cli.Store.ID, b.cli.Store.LID
	return own != nil && own.User == jid.User && own.Server == jid.Server || !lid.IsEmpty() && lid.User == jid.User && lid.Server == jid.Server
}

// Picture returns the file with the picture of a person or a group, or "" when they have none or hide it. Without a
// connection it's the one from before.
func (b *Bridge) Picture(id string) (string, error) {
	jid, err := parseChat(id)
	if err != nil {
		return "", err
	}
	if !b.IsPaired() {
		return "", ErrNotPaired
	}
	if !b.IsConnected() {
		return b.faces.Get(id, nil)
	}
	return b.faces.Get(id, func() ([]byte, error) { return b.picture(jid) })
}

func (b *Bridge) picture(whose types.JID) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	url, err := b.pictureURL(ctx, whose)
	if errors.Is(err, whatsmeow.ErrProfilePictureNotSet) || errors.Is(err, whatsmeow.ErrProfilePictureUnauthorized) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return fetchPicture(ctx, url)
}

// fetchPicture reads a picture from the address WhatsApp gave; tests replace it.
var fetchPicture = func(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("picture: HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, face.Limit+1))
}
