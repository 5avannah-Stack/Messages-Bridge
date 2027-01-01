package instagram

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
)

// person is one of a group's people.
type person struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Phone string `json:"phone"`
	Admin bool   `json:"admin"`
	Me    bool   `json:"me"`
}

// People returns who is in a group, as a JSON array. It asks Instagram, so it needs a connection.
func (b *Bridge) People(chatID string) (string, error) {
	cli, err := b.connected()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := cli.GetThread(ctx, slidetypes.MakeGetThreadInfoRequest(chatID))
	if err != nil {
		return "", err
	}
	t := resp.ThreadInfo.AsIGDirectThread
	if t == nil {
		return "", errors.New("unknown chat")
	}
	b.keepPeople(t)
	_, self := b.client()
	me := person{ID: strconv.FormatInt(self, 10), Name: b.Username(), Admin: slices.Contains(t.AdminUserIDs, b.Account()), Me: true}
	people := []person{me}
	for _, u := range t.Users {
		if u == nil || u.InteropMessagingUserFBID == self {
			continue
		}
		people = append(people, person{
			ID: strconv.FormatInt(u.InteropMessagingUserFBID, 10), Name: nameOf(u),
			Admin: slices.Contains(t.AdminUserIDs, u.ID) || slices.Contains(t.AdminUserIDs, u.PK),
		})
	}
	data, err := json.Marshal(people)
	return string(data), err
}

// Picture returns the file with the picture of a chat or of a person, or "" when there is none. Instagram gives an
// address for it with each chat it lists, which works for some days. Without a connection it's the one from before.
func (b *Bridge) Picture(id string) (string, error) {
	if !b.IsLoggedIn() {
		return "", ErrNotLoggedIn
	}
	if !b.IsConnected() {
		return b.faces.Get(id, nil)
	}
	return b.faces.Get(id, func() ([]byte, error) {
		var url string
		// One Instagram hasn't listed since pictures are kept isn't known to have none.
		if err := b.db.QueryRow(`SELECT url FROM bridge_picture WHERE id = ?`, id).Scan(&url); err != nil || url == "" {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return download(ctx, url, "image/jpeg")
	})
}

// keepPeople keeps what a chat says of its people: their names, which typing needs, and where the pictures are, a chat
// with one person's being theirs.
func (b *Bridge) keepPeople(t *slidetypes.ThreadInfo) {
	picture := func(id, url string) {
		_, _ = b.db.Exec(`INSERT OR REPLACE INTO bridge_picture (id, url) VALUES (?, ?)`, id, url)
	}
	for _, u := range t.Users {
		if u == nil {
			continue
		}
		if u.ID != "" {
			_, _ = b.db.Exec(`INSERT OR REPLACE INTO bridge_person (id, fbid, name) VALUES (?, ?, ?)`, u.ID, u.InteropMessagingUserFBID, nameOf(u))
		}
		if u.InteropMessagingUserFBID != 0 {
			picture(strconv.FormatInt(u.InteropMessagingUserFBID, 10), u.ProfilePicURL)
		}
	}
	if c := chatOf(t); c.Group {
		picture(t.ID, t.ThreadImageURL)
	} else if len(t.Users) == 1 && t.Users[0] != nil {
		picture(t.ID, t.Users[0].ProfilePicURL)
	}
}
