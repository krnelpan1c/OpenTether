package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/krnelpan1c/OpenTether/core/pairing"
	"github.com/krnelpan1c/OpenTether/desktop/config"
)

func TestServerSecurityAndPairingEndpoints(t *testing.T) {
	store, err := config.Open(filepath.Join(t.TempDir(), "desktop.json"))
	if err != nil {
		t.Fatal(err)
	}
	opened := make(chan struct{}, 1)
	ctrl := NewController(ControllerConfig{
		Store:     store,
		Version:   "test",
		WorkerExe: "fake",
		SpawnWorker: func(context.Context, string, string) error {
			return nil
		},
		OnOpen: func() { opened <- struct{}{} },
	})
	srv, err := NewServer(ctrl)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())

	// Unauthenticated request must be rejected.
	resp, err := http.Get("http://" + srv.Addr() + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth /api/state: got %d want 401", resp.StatusCode)
	}

	// Host header mismatch (DNS rebinding) must be rejected.
	req, _ := http.NewRequest(http.MethodGet, "http://"+srv.Addr()+"/api/state", nil)
	req.Host = "evil.example:8080"
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bad host: got %d want 403", resp.StatusCode)
	}

	// Authenticate via LaunchURL (sets HttpOnly cookie and redirects to /).
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	resp, err = client.Get(srv.LaunchURL())
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("LaunchURL: got %d want 200", resp.StatusCode)
	}

	// Fetch state & CSRF token.
	resp, err = client.Get("http://" + srv.Addr() + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	var snap StateSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if snap.CSRFToken == "" || snap.Version != "test" {
		t.Fatalf("unexpected state snapshot %+v", snap)
	}

	// POST without CSRF header must fail with 403.
	resp, err = client.Post("http://"+srv.Addr()+"/api/pair/invite", "application/json", bytes.NewReader([]byte("{}")))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("missing CSRF: got %d want 403", resp.StatusCode)
	}

	// POST /api/pair/invite with CSRF header returns a valid invite + SVG.
	post := func(path string, body any) *http.Response {
		b, _ := json.Marshal(body)
		r, _ := http.NewRequest(http.MethodPost, "http://"+srv.Addr()+path, bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-OpenTether-CSRF", snap.CSRFToken)
		res, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	resp = post("/api/pair/invite", map[string]any{})
	var inv InviteInfo
	if err := json.NewDecoder(resp.Body).Decode(&inv); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(inv.URI, "opentether://invite?") || !strings.Contains(inv.SVG, "<svg") {
		t.Fatalf("bad invite response (%d): %+v", resp.StatusCode, inv)
	}
	if _, err := pairing.ParseInvite(inv.URI); err != nil {
		t.Fatalf("generated invite URI did not parse: %v", err)
	}

	// POST /api/pair/manual saves a manual pairing link.
	p := pairing.Pairing{
		Name:        "Pixel 9",
		Host:        "192.168.49.1",
		Port:        47100,
		Token:       "ABCD-EFGH-IJKL-MNOP",
		Fingerprint: strings.Repeat("a1", 32),
		SSID:        "DIRECT-OT-TEST",
		Passphrase:  "password1234",
	}
	resp = post("/api/pair/manual", map[string]string{"uri": p.URI()})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pair manual: got %d want 200", resp.StatusCode)
	}
	if store.Wifi() == nil || store.Wifi().Name != "Pixel 9" {
		t.Fatalf("saved wifi missing: %+v", store.Wifi())
	}

	// POST /api/forget clears stored pairing.
	resp = post("/api/forget", map[string]any{})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || store.Wifi() != nil {
		t.Fatalf("forget failed: code=%d wifi=%+v", resp.StatusCode, store.Wifi())
	}

	// Single-instance bearer /api/open wakes OnOpen callback.
	openReq, _ := http.NewRequest(http.MethodPost, "http://"+srv.Addr()+"/api/open", nil)
	openReq.Header.Set("Authorization", "Bearer "+srv.AuthToken())
	resp, err = http.DefaultClient.Do(openReq)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/open: got %d want 200", resp.StatusCode)
	}
	select {
	case <-opened:
	case <-time.After(2 * time.Second):
		t.Fatal("OnOpen callback not triggered")
	}
}
