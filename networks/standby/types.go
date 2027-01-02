// Package standby is messages-standby's core: the store, the hub that runs each network and decides when it stays
// connected, and the line protocol ConTacts desktop speaks over standard input and output (docs/DESKTOP.md). It is a
// thin Go port of the Android app's Hub and NetworkStore; the networks themselves are networks/whatsapp and
// networks/signalbridge, which cmd/messages-standby wires in as Networks.
//
// It never logs message text, numbers or names.
package standby

import (
	"errors"
	"fmt"
)

// Version is the helper's version; Protocol the line protocol's (docs/DESKTOP.md).
const (
	Version  = "0.7.0"
	Protocol = 5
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
	LoginCode     = "code"
	LoginCookies  = "cookies"
	LoginComplete = "complete"
	LoginFailed   = "failed"
)

type LoginStep struct {
	Network string `json:"network"`
	Type    string `json:"type"`
	QR      string `json:"qr"`
	// Code is what the person types into the network's app on this phone.
	Code string `json:"code"`
	// Page is where the person logs in themselves, for a network that links with the session of its own page.
	Page  *LoginPage `json:"page"`
	Error string     `json:"error"`
}

// LoginPage is a network's own login page, and the cookies startLogin wants from it.
type LoginPage struct {
	URL string `json:"url"`
	// Done is a regular expression that the page's address matches once the person is in; the cookies count only then.
	Done    string        `json:"done"`
	Cookies []LoginCookie `json:"cookies"`
}

type LoginCookie struct {
	Name     string `json:"name"`
	Domain   string `json:"domain"`
	Required bool   `json:"required"`
}

// Login is how to link a network: by a QR code when it's empty, by a code for the account of Phone, or with the
// Cookies of a session the person opened on the network's own page, as a JSON object of names and values.
type Login struct {
	Phone   string
	Cookies string
}

type Chat struct {
	Network string `json:"network"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	Group   bool   `json:"group"`
	Phone   string `json:"phone"`
	// Handle is the other person's name on the network, where it has those. ServerID is what a server's bridge calls the
	// chat, where that differs from ID.
	Handle   string `json:"handle"`
	ServerID string `json:"serverId"`
	LastMs   int64  `json:"lastMs"`
	Unread   int    `json:"unread"`
	EndToEnd bool   `json:"endToEnd"`
	// Preview is the newest message's text, its kind when it has none, or "deleted"; "" before any message.
	Preview       string `json:"preview"`
	PreviewFromMe bool   `json:"previewFromMe"`
	// PreviewKind is the newest message's kind, or "deleted", which Preview alone can't tell from a text that says so; ""
	// before any message, and for one an older helper stored.
	PreviewKind string `json:"previewKind"`
	// SeenMs is how far someone else has read the person's messages, 0 while nobody has; SeenBy names who has read the
	// newest of those.
	SeenMs int64    `json:"seenMs"`
	SeenBy []string `json:"seenBy"`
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
	Mime        string `json:"mime"`
	FileName    string `json:"fileName"`
	Size        int64  `json:"size"`
	Seconds     int    `json:"seconds"`
	// Media is one of the Media states below.
	Media     string     `json:"media"`
	Reactions []Reaction `json:"reactions"`
	// Edited is when its text was last changed, 0 for never. Of a Deleted one only who sent it and when is left.
	Edited  int64 `json:"edited"`
	Deleted bool  `json:"deleted"`
	// Changed is what a messageChanged event is about, one of the values below; nothing else says it.
	Changed string `json:"changed,omitempty"`

	// Link is the card the sender's app made for an address in the text, or null.
	Link *Link `json:"link"`

	// Where its media is, and what the network takes to fetch it; neither leaves the helper.
	path, source string
}

// What changed about a message.
const (
	ChangedReactions = "reactions"
	ChangedMedia     = "media"
	ChangedText      = "text"
	ChangedDeleted   = "deleted"
)

// Source is what the message's network takes to fetch its media.
func (m Message) Source() string { return m.source }

// What a message's media is: none at all, saved here, still to be fetched, or lost.
const (
	MediaNone  = ""
	MediaReady = "ready"
	MediaAway  = "away" // the "media" method fetches it
	MediaGone  = "gone"
)

// Link is a web page as the sender's app showed it. Image is a small JPEG, "" without one.
type Link struct {
	URL   string `json:"url"`
	Title string `json:"title"`
	Text  string `json:"text"`
	Image []byte `json:"image"`
}

// Reaction is one person's, their only one on a message. An empty Emoji takes it back, and isn't listed.
type Reaction struct {
	Sender     string `json:"sender"`
	SenderName string `json:"senderName"`
	FromMe     bool   `json:"fromMe"`
	Emoji      string `json:"emoji"`
	Timestamp  int64  `json:"timestamp"`
}

// File is one to send: where it is, "image", "video", "audio", "voice" or "file", and what the other side shows of it.
type File struct {
	Path    string `json:"path"`
	Kind    string `json:"kind"`
	Mime    string `json:"mime"`
	Name    string `json:"name"`
	Seconds int    `json:"seconds"`
}

// MediaFile is a message's media, saved in the helper's folder.
type MediaFile struct {
	Path string `json:"path"`
	Mime string `json:"mime"`
}

// Person is one of a group's people. ID is the sender in their messages; Me is the linked account itself.
type Person struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Phone string `json:"phone"`
	Admin bool   `json:"admin"`
	Me    bool   `json:"me"`
}

// Picture is where the picture of a chat or a person is, "" without one.
type Picture struct {
	Path string `json:"path"`
}

type SendResult struct {
	LocalID string `json:"localId"`
	Network string `json:"network"`
	Chat    string `json:"chat"`
	ID      string `json:"id"`
	OK      bool   `json:"ok"`
	Error   string `json:"error"`
}

// Typing says that someone is writing, or stopped. Nobody is told when they just leave, so it ends by itself after a
// while too.
type Typing struct {
	Network    string `json:"network"`
	Chat       string `json:"chat"`
	Sender     string `json:"sender"`
	SenderName string `json:"senderName"`
	Typing     bool   `json:"typing"`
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
	CodeGone           = "gone"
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

// ErrGone is a Network's answer when nobody has a message's media any more.
var ErrGone = errors.New("gone")

// Network is one network's linked device, as the hub sees it: the Android app's Connector. Another way to link than by a
// QR code is one of the interfaces after it.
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
	// Send sends a text, or a file with text as its caption, and returns the network's id for the message. quote is the
	// message it answers, or nil.
	Send(chat, text string, file *File, quote *Message) (string, error)
	// React gives m the person's reaction, or takes back the one they gave, which emoji names.
	React(m Message, emoji string, remove bool) error
	// Edit changes the text of m, one of the person's own, and Delete deletes it for everyone. Both report what they did
	// as an event, as they do for anyone else's.
	Edit(m Message, text string) error
	Delete(m Message) error
	// FetchMedia fetches the media of a message that came without it, by its source, and returns the saved file; ErrGone
	// when it's lost. It blocks while it does.
	FetchMedia(m Message) (string, error)
	// People is who is in a group. It blocks while it asks the network.
	People(chat string) ([]Person, error)
	// Picture is the file with the picture of a chat or a person, fetched when it's older than a day, or "" without one.
	// While the network isn't connected it's the one from before.
	Picture(id string) (string, error)
	// MarkRead sends read receipts for m and everything before it in its chat.
	MarkRead(m Message) error
	Close() error
}

// CodeLinker links by a code the person types into the network's app, on the phone the account is on.
type CodeLinker interface {
	LoginCode(phone string) (string, error)
}

// CookieLinker links with the session of the network's own login page; it returns once that is done.
type CookieLinker interface {
	LoginPage() LoginPage
	LoginCookies(values string) error
}

// Named is a network that knows what its linked account is called.
type Named interface {
	Name() string
}

// Readable is a network whose own servers can read what people write; the others are end-to-end encrypted.
type Readable interface {
	Readable()
}

// Factory opens one network over its own folder.
type Factory struct {
	ID   string
	Open func(dir string, l Listener) (Network, error)
}
