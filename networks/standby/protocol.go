package standby

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"log"
	"sync"
	"time"
)

// maxLine bounds one request line; a text message is far smaller.
const maxLine = 16 << 20

// closeGrace is how long Serve lets running requests answer after its input closes.
const closeGrace = 3 * time.Second

// Server speaks docs/DESKTOP.md's line protocol: one JSON object per line, requests answered by id in any order,
// events pushed without one.
type Server struct {
	mu  sync.Mutex
	out *json.Encoder
}

func NewServer(w io.Writer) *Server {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return &Server{out: enc}
}

func (s *Server) write(v any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.out.Encode(v); err != nil {
		log.Printf("write failed (%T)", err)
	}
}

// Emit pushes an event.
func (s *Server) Emit(event string, data any) {
	s.write(struct {
		Event string `json:"event"`
		Data  any    `json:"data"`
	}{event, data})
}

type request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// params holds every method's parameters.
type params struct {
	Network   string `json:"network"`
	Standby   *bool  `json:"standby"`
	Offset    int    `json:"offset"`
	Limit     int    `json:"limit"`
	Chat      string `json:"chat"`
	BeforeMs  int64  `json:"beforeMs"`
	BeforeID  string `json:"beforeId"`
	Text      string `json:"text"`
	LocalID   string `json:"localId"`
	MessageID string `json:"messageId"`
	ReplyTo   string `json:"replyTo"`
	Emoji     string `json:"emoji"`
	File      *File  `json:"file"`
}

type Info struct {
	Version  string   `json:"version"`
	Protocol int      `json:"protocol"`
	Networks []string `json:"networks"`
}

// Serve answers requests from r until it ends, each in its own goroutine. When r closes it gives running requests
// closeGrace to answer and returns; the helper exits then (docs/DESKTOP.md, Running).
func (s *Server) Serve(r io.Reader, hub *Hub) error {
	var running sync.WaitGroup
	defer func() {
		done := make(chan struct{})
		go func() { running.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(closeGrace):
		}
	}()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), maxLine)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var req request
		if err := json.Unmarshal(line, &req); err != nil {
			s.answer(nil, nil, errorf(CodeBadRequest, "not a JSON request"))
			continue
		}
		running.Add(1)
		go func() {
			defer running.Done()
			result, err := s.call(hub, req.Method, req.Params)
			s.answer(req.ID, result, err)
		}()
	}
	return sc.Err()
}

func (s *Server) answer(id json.RawMessage, result any, err error) {
	if id == nil {
		id = json.RawMessage("null")
	}
	if err == nil {
		s.write(struct {
			ID     json.RawMessage `json:"id"`
			Result any             `json:"result"`
		}{id, result})
		return
	}
	var e *Error
	if !errors.As(err, &e) {
		e = &Error{Code: CodeInternal, Message: err.Error()}
	}
	s.write(struct {
		ID    json.RawMessage `json:"id"`
		Error *Error          `json:"error"`
	}{id, e})
}

func (s *Server) call(hub *Hub, method string, raw json.RawMessage) (any, error) {
	var p params
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, errorf(CodeBadRequest, "bad params")
		}
	}
	switch method {
	case "info":
		nets := make([]string, 0, len(hub.order))
		for _, sl := range hub.order {
			nets = append(nets, sl.id)
		}
		return Info{Version: Version, Protocol: Protocol, Networks: nets}, nil
	case "accounts":
		return hub.Accounts(), nil
	case "startLogin":
		return hub.StartLogin(p.Network)
	case "cancelLogin":
		return nil, hub.CancelLogin(p.Network)
	case "logout":
		return nil, hub.Logout(p.Network)
	case "setStandby":
		if p.Standby == nil {
			return nil, errorf(CodeBadRequest, "no standby")
		}
		return nil, hub.SetStandby(p.Network, *p.Standby)
	case "connect":
		return nil, hub.Connect(p.Network)
	case "chats":
		return hub.Chats(p.Network, p.Offset, p.Limit)
	case "history":
		return hub.History(p.Network, p.Chat, p.BeforeMs, p.BeforeID, p.Limit)
	case "send":
		return nil, hub.Send(p.Network, p.Chat, Draft{Text: p.Text, LocalID: p.LocalID, ReplyTo: p.ReplyTo, File: p.File})
	case "react":
		return nil, hub.React(p.Network, p.Chat, p.MessageID, p.Emoji)
	case "edit":
		return nil, hub.Edit(p.Network, p.Chat, p.MessageID, p.Text)
	case "delete":
		return nil, hub.Delete(p.Network, p.Chat, p.MessageID)
	case "media":
		return hub.Media(p.Network, p.Chat, p.MessageID)
	case "markRead":
		return nil, hub.MarkRead(p.Network, p.Chat, p.MessageID)
	}
	return nil, errorf(CodeUnsupported, "unknown method %q", method)
}
