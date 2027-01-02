package signalbridge

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"go.mau.fi/mautrix-signal/pkg/signalmeow"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/types"
)

func TestPeopleAndPictures(t *testing.T) {
	b, _ := linkedBridge(t)
	gid := strings.Repeat("A", 43) + "="
	g := &signalmeow.Group{AvatarPath: "groups/synthetic", Members: []*signalmeow.GroupMember{
		{ACI: self, Role: signalmeow.GroupMember_ADMINISTRATOR}, {ACI: friend, Role: signalmeow.GroupMember_DEFAULT}, {ACI: other},
	}}
	stub(t, &fetchGroup, func(context.Context, *signalmeow.Client, types.GroupIdentifier) (*signalmeow.Group, error) {
		return g, nil
	})
	avatar := "profiles/synthetic"
	stub(t, &contact, func(_ context.Context, _ *signalmeow.Client, aci uuid.UUID) (*types.Recipient, error) {
		if aci == other {
			return nil, errors.New("synthetic: no answer")
		}
		return &types.Recipient{ACI: aci, E164: "+10000000002", Profile: types.Profile{Name: "Synthetic Friend", AvatarPath: avatar}}, nil
	})
	stub(t, &groupAvatar, func(context.Context, *signalmeow.Client, *signalmeow.Group) ([]byte, error) {
		return []byte("group"), nil
	})
	stub(t, &personAvatar, func(context.Context, *signalmeow.Client, *types.Recipient) ([]byte, error) {
		return []byte("person"), nil
	})

	raw, err := b.People(gid)
	if err != nil {
		t.Fatal(err)
	}
	var got []person
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	want := []person{
		{ID: self.String(), Name: "Synthetic Friend", Phone: "10000000002", Admin: true, Me: true},
		{ID: friend.String(), Name: "Synthetic Friend", Phone: "10000000002"},
		{ID: other.String()},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("people = %+v", got)
	}

	for id, want := range map[string]string{gid: "group", friend.String(): "person"} {
		if data, err := picture(b.client(), id); err != nil || string(data) != want {
			t.Fatalf("%s: %q, %v", want, data, err)
		}
	}
	avatar, g.AvatarPath = noAvatar, ""
	for _, id := range []string{gid, friend.String()} {
		if data, err := picture(b.client(), id); err != nil || data != nil {
			t.Fatalf("none: %q, %v", data, err)
		}
	}
}
