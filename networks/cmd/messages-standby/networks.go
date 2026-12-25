package main

import (
	"strings"

	"cz.teous/messages-bridge/networks/signalbridge"
	"cz.teous/messages-bridge/networks/standby"
	"cz.teous/messages-bridge/networks/whatsapp"
)

// networks are WhatsApp and Signal; Instagram stays on the phone (docs/DESKTOP.md).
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
func (n waNet) CancelLogin()             { n.b.CancelLogin() }
func (n waNet) Connect() error           { return n.b.Connect() }
func (n waNet) Disconnect()              { n.b.Disconnect() }
func (n waNet) Logout() error            { return n.b.Logout() }
func (n waNet) Close() error             { return n.b.Close() }

func (n waNet) SendText(chat, text string) (string, error) { return n.b.SendText(chat, text, nil) }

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

func (n signalNet) SendText(chat, text string) (string, error) { return n.b.SendText(chat, text, "") }
