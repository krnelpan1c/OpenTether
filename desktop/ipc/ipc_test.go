package ipc

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"testing"
	"time"

	"github.com/krnelpan1c/OpenTether/core/pairing"
)

func sendEvent(conn net.Conn, ev Event) error {
	line, err := EncodeLine(ev)
	if err != nil {
		return err
	}
	_, err = conn.Write(line)
	return err
}

func TestSessionAuthAndStreaming(t *testing.T) {
	statusCh := make(chan Event, 4)
	statsCh := make(chan Stats, 4)
	pinCh := make(chan [2]string, 4)
	wifiCh := make(chan pairing.Pairing, 4)

	sess, err := NewSession(Request{Mode: ModeUSB}, map[string]string{"usb:1": "abc"}, "/usr/bin/adb", "test-pc", Callbacks{
		OnStatus:     func(ev Event) { statusCh <- ev },
		OnStats:      func(st Stats) { statsCh <- st },
		OnPin:        func(k, v string) { pinCh <- [2]string{k, v} },
		OnWifiPaired: func(p pairing.Pairing) { wifiCh <- p },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Stop()

	raw, err := os.ReadFile(sess.HandoffPath())
	if err != nil {
		t.Fatal(err)
	}
	var h Handoff
	if err := json.Unmarshal(raw, &h); err != nil {
		t.Fatal(err)
	}
	if h.ADBPath != "/usr/bin/adb" || h.Pins["usb:1"] != "abc" {
		t.Fatalf("unexpected handoff %+v", h)
	}

	// Bad token must be rejected without closing the listener.
	badConn, err := net.Dial("tcp", h.Addr)
	if err != nil {
		t.Fatal(err)
	}
	badLine, _ := EncodeLine(Event{Type: "hello", Token: "wrong"})
	_, _ = badConn.Write(badLine)
	_ = badConn.Close()

	// Valid worker connects and streams events.
	conn, err := net.Dial("tcp", h.Addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := sendEvent(conn, Event{Type: "hello", Token: h.Token, PID: 1234}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := sess.WaitConnected(ctx); err != nil {
		t.Fatalf("WaitConnected: %v", err)
	}

	_ = sendEvent(conn, Event{Type: "status", Connected: true, Phone: "Pixel 9", IPv6: true, Adapter: "OpenTether"})
	_ = sendEvent(conn, Event{Type: "stats", Stats: &Stats{BytesUp: 100, BytesDown: 250, TCPActive: 3}})
	_ = sendEvent(conn, Event{Type: "pin", PinKey: "usb:2", PinValue: "deadbeef"})
	p := pairing.NewInvite("test-pc").ToPairing("192.168.49.1", "Pixel 9", "feedface")
	_ = sendEvent(conn, Event{Type: "wifi_paired", Pairing: &p})

	select {
	case ev := <-statusCh:
		if !ev.Connected || ev.Phone != "Pixel 9" || ev.Adapter != "OpenTether" {
			t.Fatalf("unexpected status %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for status")
	}
	select {
	case st := <-statsCh:
		if st.BytesDown != 250 || st.TCPActive != 3 {
			t.Fatalf("unexpected stats %+v", st)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for stats")
	}
	select {
	case kv := <-pinCh:
		if kv[0] != "usb:2" || kv[1] != "deadbeef" {
			t.Fatalf("unexpected pin %v", kv)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for pin")
	}
	select {
	case got := <-wifiCh:
		if got.Name != "Pixel 9" || got.Fingerprint != "feedface" {
			t.Fatalf("unexpected wifi pairing %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for wifi_paired")
	}

	// Stop sends {"type":"stop"} and worker exits cleanly.
	sess.Stop()
	buf := make([]byte, 128)
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("expected stop command, got err: %v", err)
	}
	var cmd Command
	if err := json.Unmarshal(buf[:n], &cmd); err != nil || cmd.Type != "stop" {
		t.Fatalf("unexpected command %q (%v)", string(buf[:n]), err)
	}
	_ = sendEvent(conn, Event{Type: "stopped"})

	select {
	case <-sess.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("session did not finish after stopped event")
	}
	if err := sess.Err(); err != nil {
		t.Fatalf("unexpected final error: %v", err)
	}
}
