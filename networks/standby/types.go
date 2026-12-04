// Package standby is messages-standby's core: the store, the hub that runs each network and decides when it stays
// connected, and the line protocol ConTacts desktop speaks over standard input and output (docs/DESKTOP.md). It is a
// thin Go port of the Android app's Hub and NetworkStore; the networks themselves are networks/whatsapp and
// networks/signalbridge, which cmd/messages-standby wires in as Networks.
//
// It never logs message text, numbers or names.
package standby

import "fmt"

// Version is the helper's version; Protocol the line protocol's (docs/DESKTOP.md).
const (
	Version  = "0.2.0"
	Protocol = 1
)

// Account states, as docs/DESKTOP.md names them.
const (
	StateLoggedOut           = "logged_out"
	StateConnecting          = "connecting"
	StateConnected           = "connected"
	StateSleeping            = "sleeping"
	StateBadCredentials      = "bad_credentials"
	StateTransientDisconnect = "transient_disconnect"
)

type Account struct {
	Network   string `json:"network"`
	Linked    bool   `json:"linked"`
	AccountID string `json:"accountId"`
	Name      string `json:"name"`
	Phone     string `json:"phone"`
	State     string `json:"state"`
	Error     string `json:"error"`
	Standby   bool   `json:"standby"`
	Connected bool   `json:"connected"`
}

// LoginStep types.
const (
	LoginQR       = "qr"
	LoginComplete = "complete"
	LoginFailed   = "failed"
)

type LoginStep struct {
	Network string `json:"network"`
	Type    string `json:"type"`
	QR      string `json:"qr"`
	Error   string `json:"error"`
}

type Chat struct {
	Network  string `json:"network"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Group    bool   `json:"group"`
	Phone    string `json:"phone"`
	LastMs   int64  `json:"lastMs"`
	Unread   int    `json:"unread"`
	EndToEnd bool   `json:"endToEnd"`
	// Preview is the newest message's text, or its kind when it has none; "" before any message.
	Preview       string `json:"preview"`
	PreviewFromMe bool   `json:"previewFromMe"`
}

type Message struct {
	Network     string `json:"network"`
	Chat        string `json:"chat"`
	ID          string `json:"id"`
	Sender      string `json:"sender"`
	SenderName  string `json:"senderName"`
	SenderPhone string `json:"senderPhone"`
	FromMe      bool   `json:"fromMe"`
	Timestamp   int64  `json:"timestamp"`
	Kind        string `json:"kind"`
	Text        string `json:"text"`
	ReplyTo     string `json:"replyTo"`
	History     bool   `json:"history"`
	LocalID     string `json:"localId"`
}

type SendResult struct {
	LocalID string `json:"localId"`
	Network string `json:"network"`
	Chat    string `json:"chat"`
	ID      string `json:"id"`
	OK      bool   `json:"ok"`
	Error   string `json:"error"`
}

type ReadEvent struct {
	Network   string `json:"network"`
	Chat      string `json:"chat"`
	MessageID string `json:"messageId"`
}

// Error codes, as docs/DESKTOP.md names them.
const (
	CodeBadRequest     = "bad_request"
	CodeUnknownNetwork = "unknown_network"
	CodeNotLoggedIn    = "not_logged_in"
	CodeUnsupported    = "unsupported"
	CodeOffline        = "offline"
	CodeInternal       = "internal"
)

// Error is a request's failure with its protocol code; any other error answers as internal.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func errorf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Listener receives a network's events as its kind and JSON payload, as networks/whatsapp and networks/signalbridge
// write them (their events.go). Both packages' Listener interfaces have this one method.
type Listener interface {
	OnEvent(kind string, payload string)
}

// Network is one network's linked device, as the hub sees it: the Android app's Connector, for QR logins and text.
// Its calls may block on the network; the hub never calls them while holding its lock, since a network may report
// events from inside a call.
type Network interface {
	LoggedIn() bool
	Connected() bool
	// Account is the linked account's id, and its own number as international digits, or "" before linking.
	Account() (id, phone string)
	// LoginQR starts a QR login and returns the first code; renewed codes, success and failure come as events.
	LoginQR() (string, error)
	CancelLogin()
	Connect() error
	Disconnect()
	// Logout unlinks this device on the network. The hub wipes the network's data afterwards.
	Logout() error
	// SendText sends and returns the network's id for the message.
	SendText(chat, text string) (string, error)
	// MarkRead sends read receipts for m and everything before it in its chat.
	MarkRead(m Message) error
	Close() error
}

// Factory opens one network over its own folder.
type Factory struct {
	ID   string
	Open func(dir string, l Listener) (Network, error)
}
