package main

import (
	"encoding/json"
	"errors"
	"strings"

	"cz.teous/messages-bridge/networks/signalbridge"
	"cz.teous/messages-bridge/networks/standby"
	"cz.teous/messages-bridge/networks/whatsapp"
)

// networks are WhatsApp and Signal; a phone's build adds Instagram (instagram.go).
var networks = []standby.Factory{
	{ID: "whatsapp", Open: func(dir string, l standby.Listener) (standby.Network, error) {
		b, err := whatsapp.Open(dir, l)
		if err != nil {
			return nil, err
		}
		return waNet{b}, nil
	}},
	{ID: "signal", Open: func(dir string, l standby.Listener) (standby.Network, error) {
		b, err := signalbridge.Open(dir, l)
		if err != nil {
			return nil, err
		}
		return signalNet{b}, nil
	}},
}

type waNet struct{ b *whatsapp.Bridge }

func (n waNet) LoggedIn() bool  { return n.b.IsPaired() }
func (n waNet) Connected() bool { return n.b.IsConnected() }

// Account is the device's JID, as WhatsAppConnector names it, and the number behind it.
func (n waNet) Account() (string, string) {
	digits := n.b.Account()
	if digits == "" {
		return "", ""
	}
	return digits + "@s.whatsapp.net", digits
}

func (n waNet) LoginQR() (string, error) { return n.b.LoginQR() }

// LoginCode asks for a code for the account of phone, which the person types into WhatsApp there.
func (n waNet) LoginCode(phone string) (string, error) { return n.b.PairPhone(phone) }
func (n waNet) CancelLogin()                           { n.b.CancelLogin() }
func (n waNet) Connect() error                         { return n.b.Connect() }
func (n waNet) Disconnect()                            { n.b.Disconnect() }
func (n waNet) Logout() error                          { return n.b.Logout() }
func (n waNet) Close() error                           { return n.b.Close() }

func (n waNet) Send(chat, text string, f *standby.File, quote *standby.Message) (string, error) {
	var q *whatsapp.Quote
	if quote != nil {
		q = &whatsapp.Quote{ID: quote.ID, Sender: waSender(*quote), Text: quote.Text}
	}
	if f == nil {
		return n.b.SendText(chat, text, q)
	}
	return n.b.SendMedia(chat, f.Path, f.Kind, f.Mime, text, f.Name, int64(f.Seconds), q)
}

func (n waNet) React(m standby.Message, emoji string, remove bool) error {
	if remove {
		emoji = ""
	}
	return n.b.React(m.Chat, waSender(m), m.ID, emoji)
}

func (n waNet) Edit(m standby.Message, text string) error { return n.b.Edit(m.Chat, m.ID, text) }
func (n waNet) Delete(m standby.Message) error            { return n.b.Delete(m.Chat, m.ID) }

func (n waNet) FetchMedia(m standby.Message) (string, error) {
	path, err := n.b.FetchMedia(m.Chat, m.ID, m.Mime, m.Source())
	if errors.Is(err, whatsapp.ErrMediaGone) {
		return "", standby.ErrGone
	}
	return path, err
}

func (n waNet) People(chat string) ([]standby.Person, error) { return people(n.b.People(chat)) }
func (n waNet) Picture(id string) (string, error)            { return n.b.Picture(id) }

// people reads the list a network gives as JSON.
func people(list string, err error) ([]standby.Person, error) {
	if err != nil {
		return nil, err
	}
	var all []standby.Person
	return all, json.Unmarshal([]byte(list), &all)
}

// waSender is a message's sender as whatsapp wants it: empty for the person's own.
func waSender(m standby.Message) string {
	if m.FromMe {
		return ""
	}
	return m.Sender
}

// MarkRead names the sender only in a group, as WhatsAppConnector does.
func (n waNet) MarkRead(m standby.Message) error {
	sender := ""
	if strings.HasSuffix(m.Chat, "@g.us") {
		sender = m.Sender
	}
	return n.b.MarkRead(m.Chat, sender, m.ID, m.Timestamp)
}

type signalNet struct{ b *signalbridge.Bridge }

func (n signalNet) LoggedIn() bool                   { return n.b.IsLinked() }
func (n signalNet) Connected() bool                  { return n.b.IsConnected() }
func (n signalNet) Account() (string, string)        { return n.b.Account(), n.b.Number() }
func (n signalNet) LoginQR() (string, error)         { return n.b.LoginQR() }
func (n signalNet) CancelLogin()                     { n.b.CancelLogin() }
func (n signalNet) Connect() error                   { return n.b.Connect() }
func (n signalNet) Disconnect()                      { n.b.Disconnect() }
func (n signalNet) Logout() error                    { return n.b.Logout() }
func (n signalNet) Close() error                     { return n.b.Close() }
func (n signalNet) MarkRead(m standby.Message) error { return n.b.MarkRead(m.Chat, m.ID) }

func (n signalNet) React(m standby.Message, emoji string, remove bool) error {
	return n.b.React(m.Chat, m.ID, emoji, remove)
}

func (n signalNet) Edit(m standby.Message, text string) error {
	return n.b.Edit(m.Chat, m.ID, text, m.ReplyTo)
}

func (n signalNet) Delete(m standby.Message) error { return n.b.Delete(m.Chat, m.ID) }

func (n signalNet) Send(chat, text string, f *standby.File, quote *standby.Message) (string, error) {
	replyTo := ""
	if quote != nil {
		replyTo = quote.ID
	}
	if f == nil {
		return n.b.SendText(chat, text, replyTo)
	}
	return n.b.SendMedia(chat, f.Path, f.Kind, f.Mime, text, f.Name, int64(f.Seconds), replyTo)
}

func (n signalNet) People(chat string) ([]standby.Person, error) { return people(n.b.People(chat)) }
func (n signalNet) Picture(id string) (string, error)            { return n.b.Picture(id) }

func (n signalNet) FetchMedia(m standby.Message) (string, error) {
	path, err := n.b.FetchMedia(m.Chat, m.ID, m.Mime, m.Source())
	if errors.Is(err, signalbridge.ErrMediaGone) {
		return "", standby.ErrGone
	}
	return path, err
}
