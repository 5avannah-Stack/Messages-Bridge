package signalbridge

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"go.mau.fi/mautrix-signal/pkg/libsignalgo"
	"go.mau.fi/mautrix-signal/pkg/signalmeow"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/types"
)

// person is one of a group's people.
type person struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Phone string `json:"phone"`
	Admin bool   `json:"admin"`
	Me    bool   `json:"me"`
}

// What a picture is fetched with; tests replace these.
var (
	fetchGroup = func(ctx context.Context, cli *signalmeow.Client, gid types.GroupIdentifier) (*signalmeow.Group, error) {
		g, _, err := cli.RetrieveGroupByID(ctx, gid, 0)
		if err == nil && g == nil {
			err = errors.New("unknown group")
		}
		return g, err
	}
	groupAvatar = func(ctx context.Context, cli *signalmeow.Client, g *signalmeow.Group) ([]byte, error) {
		return cli.DownloadGroupAvatar(ctx, g.AvatarPath, g.GroupMasterKey)
	}
	personAvatar = func(ctx context.Context, cli *signalmeow.Client, r *types.Recipient) ([]byte, error) {
		return cli.DownloadUserAvatar(ctx, r.Profile.AvatarPath, r.Profile.Key)
	}
)

// noAvatar is how signalmeow writes that somebody has no picture.
const noAvatar = "clear"

// People returns who is in a group, as a JSON array. It asks Signal, so it needs a connection.
func (b *Bridge) People(chat string) (string, error) {
	cli := b.client()
	if cli == nil {
		return "", ErrNotLinked
	}
	if !isGroup(chat) {
		return "", errors.New("not a group")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	g, err := fetchGroup(ctx, cli, types.GroupIdentifier(chat))
	if err != nil {
		return "", err
	}
	people := make([]person, 0, len(g.Members))
	for _, m := range g.Members {
		one := person{ID: m.ACI.String(), Admin: m.Role == signalmeow.GroupMember_ADMINISTRATOR, Me: m.ACI == cli.Store.ACI}
		// Somebody Signal says nothing about, or not in time, is still one of them.
		if r, err := contact(ctx, cli, m.ACI); err == nil && r != nil {
			one.Name, one.Phone = nameOf(r), digits(r.E164)
		}
		people = append(people, one)
	}
	data, err := json.Marshal(people)
	return string(data), err
}

// Picture returns the file with the picture of a person or a group, or "" when they have none. Without a connection it's
// the one from before.
func (b *Bridge) Picture(id string) (string, error) {
	cli := b.client()
	if cli == nil {
		return "", ErrNotLinked
	}
	if !connected(cli) {
		return b.faces.Get(id, nil)
	}
	return b.faces.Get(id, func() ([]byte, error) { return picture(cli, id) })
}

func picture(cli *signalmeow.Client, id string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if isGroup(id) {
		g, err := fetchGroup(ctx, cli, types.GroupIdentifier(id))
		if err != nil || g.AvatarPath == "" {
			return nil, err
		}
		return groupAvatar(ctx, cli, g)
	}
	sid, err := libsignalgo.ServiceIDFromString(id)
	if err != nil {
		return nil, err
	}
	if sid.Type != libsignalgo.ServiceIDTypeACI || sid.UUID == uuid.Nil {
		return nil, nil
	}
	r, err := contact(ctx, cli, sid.UUID)
	if err != nil {
		return nil, err
	}
	if r == nil || r.Profile.AvatarPath == "" || r.Profile.AvatarPath == noAvatar {
		return nil, nil
	}
	return personAvatar(ctx, cli, r)
}
