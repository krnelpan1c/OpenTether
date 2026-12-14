package pairing

import (
	"strings"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	p := Pairing{
		Name:        "Pixel 9",
		Host:        "192.168.49.1",
		Port:        47100,
		Token:       "K7Q2-M9XD",
		Fingerprint: strings.Repeat("ab", 32),
		SSID:        "DIRECT-ot-OpenTether",
		Passphrase:  "pass word&=?",
	}
	got, err := Parse(p.URI())
	if err != nil {
		t.Fatal(err)
	}
	if got != p {
		t.Fatalf("got %+v want %+v", got, p)
	}
}

func TestRejectsIncomplete(t *testing.T) {
	for _, uri := range []string{
		"https://example.com",
		"opentether://pair?h=1.2.3.4&p=1",
		"opentether://pair?h=1.2.3.4&p=0&t=x&fp=" + strings.Repeat("a", 64),
	} {
		if _, err := Parse(uri); err == nil {
			t.Errorf("%q: expected error", uri)
		}
	}
}

func TestInviteRoundTrip(t *testing.T) {
	inv := NewInvite("My Laptop")
	got, err := ParseInvite(inv.URI())
	if err != nil {
		t.Fatal(err)
	}
	if got != inv {
		t.Fatalf("got %+v want %+v", got, inv)
	}
	if !strings.HasPrefix(inv.SSID, "DIRECT-OT-") {
		t.Fatalf("unexpected SSID %q", inv.SSID)
	}
	p := inv.ToPairing("", "Pixel 9", strings.Repeat("ab", 32))
	if p.Host != DefaultWifiHost || p.Port != DefaultWifiPort || p.Token != inv.Token || p.SSID != inv.SSID {
		t.Fatalf("unexpected pairing %+v", p)
	}
}

func TestInviteRejectsInvalid(t *testing.T) {
	for _, uri := range []string{
		"opentether://pair?h=1.2.3.4&p=1",
		"opentether://invite?s=MyWifi&k=12345678&t=ABCD-EFGH&p=47100",
		"opentether://invite?s=DIRECT-OT-1234&k=short&t=ABCD-EFGH&p=47100",
		"opentether://invite?s=DIRECT-OT-1234&k=12345678&t=&p=47100",
		"opentether://invite?s=DIRECT-OT-1234&k=12345678&t=ABCD-EFGH&p=0",
	} {
		if _, err := ParseInvite(uri); err == nil {
			t.Errorf("%q: expected error", uri)
		}
	}
}
