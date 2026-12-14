// Package pairing encodes the information a desktop needs to connect to a
// phone over Wi-Fi Direct. The phone shows it as a QR code and as text the
// user can paste.
package pairing

import (
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// Scheme is the URI scheme used for pairing links.
const Scheme = "opentether"

const (
	// DefaultWifiHost is the standard Android Wi-Fi Direct group owner address.
	DefaultWifiHost = "192.168.49.1"
	// DefaultWifiPort is the default UDP port for Wi-Fi Direct QUIC sessions.
	DefaultWifiPort = 47100
)

// Pairing describes how to reach and authenticate a phone.
type Pairing struct {
	Name        string `json:"name,omitempty"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Token       string `json:"token"`
	Fingerprint string `json:"fingerprint"`
	// SSID and Passphrase of the phone's Wi-Fi Direct group, so the desktop
	// can join it.
	SSID       string `json:"ssid,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`
}

// Addr returns host:port.
func (p Pairing) Addr() string { return net.JoinHostPort(p.Host, strconv.Itoa(p.Port)) }

// URI encodes p as an opentether://pair link.
func (p Pairing) URI() string {
	q := url.Values{}
	q.Set("h", p.Host)
	q.Set("p", strconv.Itoa(p.Port))
	q.Set("t", p.Token)
	q.Set("fp", p.Fingerprint)
	if p.Name != "" {
		q.Set("n", p.Name)
	}
	if p.SSID != "" {
		q.Set("s", p.SSID)
	}
	if p.Passphrase != "" {
		q.Set("k", p.Passphrase)
	}
	return Scheme + "://pair?" + q.Encode()
}

// Parse decodes a link produced by URI.
func Parse(uri string) (Pairing, error) {
	u, err := url.Parse(strings.TrimSpace(uri))
	if err != nil {
		return Pairing{}, err
	}
	if u.Scheme != Scheme || u.Host != "pair" {
		return Pairing{}, errors.New("not an opentether://pair link")
	}
	q := u.Query()
	p := Pairing{
		Name:        q.Get("n"),
		Host:        q.Get("h"),
		Token:       q.Get("t"),
		Fingerprint: strings.ToLower(q.Get("fp")),
		SSID:        q.Get("s"),
		Passphrase:  q.Get("k"),
	}
	if p.Port, err = strconv.Atoi(q.Get("p")); err != nil || p.Port <= 0 || p.Port > 65535 {
		return Pairing{}, fmt.Errorf("invalid port %q", q.Get("p"))
	}
	if p.Host == "" || p.Token == "" || len(p.Fingerprint) != 64 {
		return Pairing{}, errors.New("pairing link is missing the host, token or fingerprint")
	}
	return p, nil
}

// Invite is generated offline by the desktop and encoded as a QR code for the
// phone to scan. When scanned, the phone starts its Wi-Fi Direct group with
// SSID and Passphrase and accepts Token so the desktop can join and pin the
// phone's certificate via mutual HMAC proof.
type Invite struct {
	SSID       string `json:"ssid"`
	Passphrase string `json:"passphrase"`
	Token      string `json:"token"`
	Port       int    `json:"port"`
	ClientName string `json:"clientName,omitempty"`
}

const (
	ssidAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	passAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"
)

// NewInvite generates a fresh random Wi-Fi Direct pairing invite.
func NewInvite(clientName string) Invite {
	return Invite{
		SSID:       "DIRECT-OT-" + randString(6, ssidAlphabet),
		Passphrase: randString(12, passAlphabet),
		Token:      newToken(),
		Port:       DefaultWifiPort,
		ClientName: strings.TrimSpace(clientName),
	}
}

// URI encodes inv as an opentether://invite link suitable for a QR code.
func (inv Invite) URI() string {
	q := url.Values{}
	q.Set("s", inv.SSID)
	q.Set("k", inv.Passphrase)
	q.Set("t", inv.Token)
	port := inv.Port
	if port <= 0 {
		port = DefaultWifiPort
	}
	q.Set("p", strconv.Itoa(port))
	if inv.ClientName != "" {
		q.Set("c", inv.ClientName)
	}
	return Scheme + "://invite?" + q.Encode()
}

// ToPairing turns an invite into a Pairing once the phone's host, name, and
// verified certificate fingerprint are known (or with empty fingerprint before
// first connection).
func (inv Invite) ToPairing(host, name, fingerprint string) Pairing {
	if host == "" {
		host = DefaultWifiHost
	}
	port := inv.Port
	if port <= 0 {
		port = DefaultWifiPort
	}
	return Pairing{
		Name:        name,
		Host:        host,
		Port:        port,
		Token:       inv.Token,
		Fingerprint: strings.ToLower(fingerprint),
		SSID:        inv.SSID,
		Passphrase:  inv.Passphrase,
	}
}

// ParseInvite decodes a desktop-generated opentether://invite QR link.
func ParseInvite(uri string) (Invite, error) {
	u, err := url.Parse(strings.TrimSpace(uri))
	if err != nil {
		return Invite{}, err
	}
	if u.Scheme != Scheme || u.Host != "invite" {
		return Invite{}, errors.New("not an opentether://invite QR code")
	}
	q := u.Query()
	inv := Invite{
		SSID:       q.Get("s"),
		Passphrase: q.Get("k"),
		Token:      q.Get("t"),
		ClientName: q.Get("c"),
	}
	if rawPort := q.Get("p"); rawPort == "" {
		inv.Port = DefaultWifiPort
	} else if inv.Port, err = strconv.Atoi(rawPort); err != nil || inv.Port <= 0 || inv.Port > 65535 {
		return Invite{}, fmt.Errorf("invalid port %q", rawPort)
	}
	if !validDirectSSID(inv.SSID) {
		return Invite{}, errors.New("invite SSID must start with DIRECT-xy and be 9 to 32 characters")
	}
	if len(inv.Passphrase) < 8 || len(inv.Passphrase) > 63 {
		return Invite{}, errors.New("invite passphrase must be 8 to 63 characters")
	}
	if len(inv.Token) < 8 {
		return Invite{}, errors.New("invite is missing a valid pairing token")
	}
	return inv, nil
}

// validDirectSSID checks Android WifiP2pConfig.Builder's DIRECT-xy... rule.
func validDirectSSID(s string) bool {
	if len(s) < 9 || len(s) > 32 || !strings.HasPrefix(s, "DIRECT-") {
		return false
	}
	for i := 7; i < 9; i++ {
		c := s[i]
		isAlnum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlnum {
			return false
		}
	}
	return true
}

func randString(n int, alphabet string) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	out := make([]byte, n)
	for i, v := range b {
		out[i] = alphabet[int(v)%len(alphabet)]
	}
	return string(out)
}

func newToken() string {
	b := make([]byte, 10)
	_, _ = rand.Read(b)
	s := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
	return s[0:4] + "-" + s[4:8] + "-" + s[8:12] + "-" + s[12:16]
}
