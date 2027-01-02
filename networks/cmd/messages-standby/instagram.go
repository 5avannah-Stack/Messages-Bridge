//go:build android || phone

package main

import (
	"errors"

	"cz.teous/messages-bridge/networks/instagram"
	"cz.teous/messages-bridge/networks/standby"
)

// Instagram is only in the phone's build (docs/DESKTOP.md): each more session raises the chance that Instagram asks for
// a check or blocks the account.
func init() {
	networks = append(networks, standby.Factory{ID: "instagram", Open: func(dir string, l standby.Listener) (standby.Network, error) {
		b, err := instagram.Open(dir, l)
		if err != nil {
			return nil, err
		}
		return igNet{b}, nil
	}})
}

type igNet struct{ b *instagram.Bridge }

func (n igNet) LoggedIn() bool            { return n.b.IsLoggedIn() }
func (n igNet) Connected() bool           { return n.b.IsConnected() }
func (n igNet) Account() (string, string) { return n.b.Account(), "" }
func (n igNet) LoginQR() (string, error)  { return "", errors.New("Instagram has no QR login") }
func (n igNet) CancelLogin()              {}
func (n igNet) Connect() error            { return n.b.Connect() }
func (n igNet) Disconnect()               { n.b.Disconnect() }
func (n igNet) Logout() error             { return n.b.Logout() }
func (n igNet) Close() error              { return n.b.Close() }

// Readable: Meta can read Instagram's messages.
func (n igNet) Readable() {}

// Name is the account's own, as Instagram writes it.
func (n igNet) Name() string {
	if name := n.b.Username(); name != "" {
		return "@" + name
	}
	return ""
}

// LoginPage asks for the session itself, and for what Instagram uses to route and trust it. Done is where Instagram lands
// once the person is in: the feed, the inbox or a thread, or the one-tap prompt.
func (n igNet) LoginPage() standby.LoginPage {
	page := standby.LoginPage{
		URL:  "https://www.instagram.com/accounts/login/",
		Done: `^https://www\.instagram\.com/(?:direct/(?:inbox/|t/[0-9]+/)?|accounts/onetap/)?(?:\?.*)?$`,
	}
	for _, name := range []string{"sessionid", "csrftoken", "ds_user_id", "rur", "shbid", "shbts", "mid", "ig_did"} {
		page.Cookies = append(page.Cookies, standby.LoginCookie{Name: name, Domain: "instagram.com", Required: len(page.Cookies) < 3})
	}
	return page
}

func (n igNet) LoginCookies(values string) error {
	_, err := n.b.LoginCookies(values)
	return err
}

func (n igNet) Send(chat, text string, f *standby.File, quote *standby.Message) (string, error) {
	replyTo := ""
	if quote != nil {
		replyTo = quote.ID
	}
	if f == nil {
		return n.b.SendText(chat, text, replyTo)
	}
	return n.b.SendMedia(chat, f.Path, f.Kind, f.Mime, text, f.Name, int64(f.Seconds), replyTo)
}

func (n igNet) React(m standby.Message, emoji string, remove bool) error {
	return n.b.React(m.Chat, m.ID, emoji, remove)
}

func (n igNet) Edit(m standby.Message, text string) error { return n.b.Edit(m.Chat, m.ID, text) }
func (n igNet) Delete(m standby.Message) error            { return n.b.Delete(m.Chat, m.ID) }
func (n igNet) MarkRead(m standby.Message) error          { return n.b.MarkRead(m.Chat, m.ID, m.Timestamp) }

func (n igNet) People(chat string) ([]standby.Person, error) { return people(n.b.People(chat)) }
func (n igNet) Picture(id string) (string, error)            { return n.b.Picture(id) }

func (n igNet) FetchMedia(m standby.Message) (string, error) {
	path, err := n.b.FetchMedia(m.Chat, m.ID, m.Mime, m.Source())
	if errors.Is(err, instagram.ErrMediaGone) {
		return "", standby.ErrGone
	}
	return path, err
}
