package face

import (
	"errors"
	"os"
	"testing"
	"time"
)

func TestAPictureIsAskedForOnceADayAndStaysWhenTheNetworkFails(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	asked := 0
	answer := func(data string, err error) func() ([]byte, error) {
		return func() ([]byte, error) { asked++; return []byte(data), err }
	}
	get := func(fetch func() ([]byte, error)) string {
		t.Helper()
		path, err := s.Get("1000777@s.whatsapp.net", fetch)
		if err != nil {
			t.Fatal(err)
		}
		if path == "" {
			return ""
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if got := get(nil); got != "" {
		t.Fatalf("offline without one: %q", got)
	}
	if _, err := s.Get("1000777@s.whatsapp.net", answer("", errors.New("no connection"))); err == nil {
		t.Fatal("a failure passed for somebody without a picture")
	}
	if got := get(answer("one", nil)) + get(answer("two", nil)); got != "oneone" || asked != 2 {
		t.Fatalf("got %q after %d questions", got, asked)
	}
	path, _ := s.Get("1000777@s.whatsapp.net", nil)
	old := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if got := get(answer("", errors.New("no connection"))) + get(nil) + get(answer("two", nil)); got != "oneonetwo" {
		t.Fatalf("a day later: %q", got)
	}
	_ = os.Chtimes(path, old, old)
	if got := get(answer("", nil)) + get(answer("three", nil)); got != "" {
		t.Fatalf("a picture taken down shows %q", got)
	}
}
