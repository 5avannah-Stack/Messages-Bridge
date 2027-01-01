package whatsapp

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

func TestPeople(t *testing.T) {
	b, _, _ := open(t)
	if _, err := b.People(group.String()); !errors.Is(err, ErrNotPaired) {
		t.Fatalf("before pairing: %v", err)
	}
	pairOffline(t, b)
	ctx := context.Background()
	if err := b.cli.Store.Contacts.PutContactName(ctx, friend, "Synthetic", "Synthetic Friend"); err != nil {
		t.Fatal(err)
	}
	b.groupInfo = func(_ context.Context, asked types.JID) (*types.GroupInfo, error) {
		if asked != group {
			t.Errorf("asked about %v", asked)
		}
		return &types.GroupInfo{Participants: []types.GroupParticipant{
			{JID: lid, LID: lid, PhoneNumber: self, IsSuperAdmin: true},
			{JID: types.NewJID("100000000000009", types.HiddenUserServer), PhoneNumber: friend, IsAdmin: true},
			{JID: types.NewJID("100000000000008", types.HiddenUserServer)},
		}}, nil
	}
	raw, err := b.People(group.String())
	if err != nil {
		t.Fatal(err)
	}
	var got []person
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	want := []person{
		{ID: lid.String(), Phone: self.User, Admin: true, Me: true},
		{ID: "100000000000009@lid", Name: "Synthetic Friend", Phone: friend.User, Admin: true},
		{ID: "100000000000008@lid"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("people = %+v", got)
	}
}

func TestPicture(t *testing.T) {
	b, _, _ := open(t)
	stub := fetchPicture
	t.Cleanup(func() { fetchPicture = stub })
	fetchPicture = func(_ context.Context, url string) ([]byte, error) { return []byte(url), nil }
	b.pictureURL = func(_ context.Context, whose types.JID) (string, error) {
		if whose == friend {
			return "https://example.invalid/friend", nil
		}
		return "", whatsmeow.ErrProfilePictureUnauthorized
	}
	if data, err := b.picture(friend); err != nil || string(data) != "https://example.invalid/friend" {
		t.Fatalf("friend: %q, %v", data, err)
	}
	// Somebody who hides it has none, which isn't a failure to try again at once.
	if data, err := b.picture(lid); err != nil || data != nil {
		t.Fatalf("hidden: %q, %v", data, err)
	}
}
