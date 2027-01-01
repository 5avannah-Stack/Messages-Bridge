package instagram

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"testing"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
)

func fbid(id int64) string { return strconv.FormatInt(id, 10) }

func TestPeopleAndPictures(t *testing.T) {
	stub(t, &download, func(_ context.Context, url, _ string) ([]byte, error) { return []byte(url), nil })
	b, _, f := loggedIn(t)
	b.emit("state", state{State: "connected"})
	const second = friend + 1
	f.also = func(t *slidetypes.ThreadInfo) {
		t.IsGroup, t.ThreadTitle, t.ThreadImageURL = true, "Synthetic Group", "https://example.invalid/group"
		t.Users[0].ProfilePicURL = "https://example.invalid/friend"
		t.Users = append(t.Users, &slidetypes.User{ID: "3", Username: "synthetic.second", InteropMessagingUserFBID: second})
		t.AdminUserIDs = []string{"1", "3"}
	}
	picture := func(id string) string {
		t.Helper()
		path, err := b.Picture(id)
		if err != nil {
			t.Fatal(err)
		}
		if path == "" {
			return ""
		}
		data, _ := os.ReadFile(path)
		return string(data)
	}
	// Nothing is known of somebody Instagram hasn't listed yet, and that isn't kept as "none".
	if _, err := b.Picture(fbid(second)); err == nil {
		t.Fatal("a picture of somebody unknown")
	}

	raw, err := b.People(threadID)
	if err != nil {
		t.Fatal(err)
	}
	var got []person
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	want := []person{
		{ID: fbid(self), Name: "synthetic.self", Admin: true, Me: true},
		{ID: fbid(friend), Name: "Synthetic Friend"},
		{ID: fbid(second), Name: "synthetic.second", Admin: true},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("people = %+v", got)
	}
	if one, all, none := picture(fbid(friend)), picture(threadID), picture(fbid(second)); one != "https://example.invalid/friend" || all != "https://example.invalid/group" || none != "" {
		t.Fatalf("pictures: %q, %q, %q", one, all, none)
	}
}
