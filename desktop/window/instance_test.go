package window

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestSingleInstanceWakeAndCleanup(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "ui-instance.json")

	if TryWakeExisting(lockPath) {
		t.Fatal("expected false when no instance file exists")
	}

	const tok = "test-bearer-token"
	woke := false
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/open" && r.Header.Get("Authorization") == "Bearer "+tok {
			woke = true
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer ts.Close()

	addr := strings.TrimPrefix(ts.URL, "http://")
	cleanup, err := RegisterInstance(lockPath, addr, tok)
	if err != nil {
		t.Fatal(err)
	}
	if !TryWakeExisting(lockPath) || !woke {
		t.Fatal("expected existing instance to wake")
	}

	cleanup()
	if TryWakeExisting(lockPath) {
		t.Fatal("expected false after cleanup")
	}
}
