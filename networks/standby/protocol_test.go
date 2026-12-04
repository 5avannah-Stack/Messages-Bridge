package standby

import (
	"bufio"
	"encoding/json"
	"io"
	"testing"
	"time"
)

// wire runs a Server over pipes, as ConTacts would: requests in, answers and events out.
type wire struct {
	t     *testing.T
	in    *io.PipeWriter
	lines chan map[string]any
	done  chan error
}

func newWire(t *testing.T, e *env) *wire {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	srv := NewServer(outW)
	// The hub's events go out on the same stream as the answers.
	e.hub.emit = srv.Emit
	w := &wire{t: t, in: inW, lines: make(chan map[string]any, 100), done: make(chan error, 1)}
	go func() {
		sc := bufio.NewScanner(outR)
		for sc.Scan() {
			var m map[string]any
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				t.Errorf("not one JSON object per line: %q", sc.Text())
			}
			w.lines <- m
		}
	}()
	go func() { w.done <- srv.Serve(inR, e.hub) }()
	t.Cleanup(func() { inW.Close(); outW.Close() })
	return w
}

func (w *wire) send(line string) {
	w.t.Helper()
	if _, err := io.WriteString(w.in, line+"\n"); err != nil {
		w.t.Fatal(err)
	}
}

// next reads lines until one matches.
func (w *wire) next(match func(map[string]any) bool) map[string]any {
	w.t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case m := <-w.lines:
			if match(m) {
				return m
			}
		case <-timeout:
			w.t.Fatal("no matching line")
		}
	}
}

func (w *wire) answer(id float64) map[string]any {
	w.t.Helper()
	return w.next(func(m map[string]any) bool { return m["id"] == id })
}

func errCode(m map[string]any) string {
	e, _ := m["error"].(map[string]any)
	c, _ := e["code"].(string)
	return c
}

func TestProtocol(t *testing.T) {
	e := newEnv(t, false)
	w := newWire(t, e)

	w.send(`{"id": 1, "method": "info"}`)
	info := w.answer(1)["result"].(map[string]any)
	if info["version"] != Version || info["protocol"] != float64(Protocol) || len(info["networks"].([]any)) != 1 {
		t.Fatalf("info = %v", info)
	}

	w.send(`{"id": 2, "method": "accounts", "params": {}}`)
	accounts := w.answer(2)["result"].([]any)
	a := accounts[0].(map[string]any)
	if a["network"] != "whatsapp" || a["linked"] != false || a["state"] != StateLoggedOut || a["standby"] != false {
		t.Fatalf("accounts = %v", accounts)
	}

	for id, c := range map[float64]struct{ line, code string }{
		3: {`{"id": 3, "method": "sendFax"}`, CodeUnsupported},
		4: {`{"id": 4, "method": "chats", "params": {"network": "telegram"}}`, CodeUnknownNetwork},
		5: {`{"id": 5, "method": "send", "params": {"network": "whatsapp", "chat": "x", "text": "y", "localId": "l"}}`, CodeNotLoggedIn},
		6: {`{"id": 6, "method": "setStandby", "params": {"network": "whatsapp"}}`, CodeBadRequest},
		7: {`{"id": 7, "method": "chats", "params": {"network": 5}}`, CodeBadRequest},
	} {
		w.send(c.line)
		if got := errCode(w.answer(id)); got != c.code {
			t.Fatalf("request %v: code %q, want %q", id, got, c.code)
		}
	}

	w.send(`not json`)
	if m := w.next(func(m map[string]any) bool { return m["error"] != nil && m["id"] == nil }); errCode(m) != CodeBadRequest {
		t.Fatalf("bad line answered %v", m)
	}

	// Methods with no result answer null; the change comes as an event too.
	// The event may come before the answer.
	w.send(`{"id": 8, "method": "setStandby", "params": {"network": "whatsapp", "standby": true}}`)
	var answer, ev map[string]any
	for answer == nil || ev == nil {
		m := w.next(func(m map[string]any) bool { return m["id"] == float64(8) || m["event"] == "account" })
		if m["event"] != nil {
			ev = m
		} else {
			answer = m
		}
	}
	if answer["result"] != nil || answer["error"] != nil {
		t.Fatalf("setStandby answered %v", answer)
	}
	if _, hasID := ev["id"]; hasID || ev["data"].(map[string]any)["standby"] != true {
		t.Fatalf("account event = %v", ev)
	}

	// A login: the first code answers, a renewed one comes as an event.
	w.send(`{"id": "login-1", "method": "startLogin", "params": {"network": "whatsapp"}}`)
	login := w.next(func(m map[string]any) bool { return m["id"] == "login-1" })["result"].(map[string]any)
	if login["type"] != LoginQR || login["qr"] != "qr-1" || login["network"] != "whatsapp" {
		t.Fatalf("startLogin = %v", login)
	}
	e.net().event("qr", map[string]any{"code": "qr-2"})
	ev = w.next(func(m map[string]any) bool { return m["event"] == "login" })
	if ev["data"].(map[string]any)["qr"] != "qr-2" {
		t.Fatalf("login event = %v", ev)
	}
	w.send(`{"id": 9, "method": "cancelLogin", "params": {"network": "whatsapp"}}`)
	w.answer(9)

	// An empty page is [], not null.
	w.send(`{"id": 10, "method": "chats", "params": {"network": "whatsapp", "offset": 0, "limit": 20}}`)
	if chats, ok := w.answer(10)["result"].([]any); !ok || len(chats) != 0 {
		t.Fatal("empty chats isn't []")
	}
	w.send(`{"id": 11, "method": "history", "params": {"network": "whatsapp", "chat": "x"}}`)
	if page := w.answer(11)["result"].(map[string]any); page["more"] != false || len(page["messages"].([]any)) != 0 {
		t.Fatalf("history = %v", page)
	}

	// Closing standard input ends Serve.
	w.in.Close()
	select {
	case err := <-w.done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve didn't return when its input closed")
	}
}

// Requests run concurrently: a slow one doesn't hold up the next.
func TestProtocolConcurrent(t *testing.T) {
	e := newEnv(t, true)
	e.net().connectErr = errOffline
	e.hub.sendWait = time.Second
	w := newWire(t, e)
	w.send(`{"id": 1, "method": "send", "params": {"network": "whatsapp", "chat": "` + testChat + `", "text": "hi", "localId": "l1"}}`)
	w.send(`{"id": 2, "method": "info"}`)
	first := w.next(func(m map[string]any) bool { return m["id"] != nil })
	if first["id"] != float64(1) && first["id"] != float64(2) {
		t.Fatalf("first answer = %v", first)
	}
	// The send answers null at once and fails later as an event.
	ev := w.next(func(m map[string]any) bool { return m["event"] == "send" })
	if d := ev["data"].(map[string]any); d["ok"] != false || d["error"] != "offline" || d["localId"] != "l1" {
		t.Fatalf("send event = %v", ev)
	}
}
