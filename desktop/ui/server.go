package ui

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"time"
)

//go:embed web/*
var webFS embed.FS

// Server serves the embedded Material 3 Expressive web UI and REST/SSE API on
// a hardened 127.0.0.1 ephemeral port.
type Server struct {
	ctrl      *Controller
	ln        net.Listener
	srv       *http.Server
	addr      string
	authToken string
	csrfToken string
}

const sessionCookieName = "ot_session"

// NewServer starts listening on 127.0.0.1:0 with fresh random auth & CSRF
// tokens.
func NewServer(ctrl *Controller) (*Server, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen local UI server: %w", err)
	}
	s := &Server{
		ctrl:      ctrl,
		ln:        ln,
		addr:      ln.Addr().String(),
		authToken: randHex(32),
		csrfToken: randHex(32),
	}
	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		ln.Close()
		return nil, err
	}
	fileServer := http.FileServer(http.FS(sub))

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			if tok := r.URL.Query().Get("token"); tok != "" {
				if subtle.ConstantTimeCompare([]byte(tok), []byte(s.authToken)) == 1 {
					http.SetCookie(w, &http.Cookie{
						Name:     sessionCookieName,
						Value:    s.authToken,
						Path:     "/",
						HttpOnly: true,
						SameSite: http.SameSiteStrictMode,
					})
					http.Redirect(w, r, "/", http.StatusFound)
					return
				}
				http.Error(w, "Invalid session token", http.StatusUnauthorized)
				return
			}
			if !s.hasValidCookie(r) {
				http.Error(w, "Open OpenTether from its tray icon or launcher.", http.StatusUnauthorized)
				return
			}
		} else if !s.hasValidCookie(r) {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		fileServer.ServeHTTP(w, r)
	})

	mux.HandleFunc("/api/state", s.requireAuth(false, s.handleState))
	mux.HandleFunc("/api/events", s.requireAuth(false, s.handleEvents))
	mux.HandleFunc("/api/devices", s.requireAuth(false, s.handleDevices))
	mux.HandleFunc("/api/connect/usb", s.requireAuth(true, s.handleConnectUSB))
	mux.HandleFunc("/api/connect/wifi", s.requireAuth(true, s.handleConnectWifi))
	mux.HandleFunc("/api/disconnect", s.requireAuth(true, s.handleDisconnect))
	mux.HandleFunc("/api/pair/invite", s.requireAuth(true, s.handlePairInvite))
	mux.HandleFunc("/api/pair/manual", s.requireAuth(true, s.handlePairManual))
	mux.HandleFunc("/api/forget", s.requireAuth(true, s.handleForget))
	mux.HandleFunc("/api/verbose", s.requireAuth(true, s.handleVerbose))
	mux.HandleFunc("/api/quit", s.requireAuth(true, s.handleQuit))
	mux.HandleFunc("/api/open", s.handleOpen)

	s.srv = &http.Server{
		Handler:           s.hostGuard(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() { _ = s.srv.Serve(ln) }()
	return s, nil
}

// Addr returns the bound 127.0.0.1:<port> address.
func (s *Server) Addr() string { return s.addr }

// AuthToken returns the bearer/launch token (for single-instance handoff).
func (s *Server) AuthToken() string { return s.authToken }

// LaunchURL returns the authenticated localhost URL to open in the app window.
func (s *Server) LaunchURL() string {
	return fmt.Sprintf("http://%s/?token=%s", s.addr, s.authToken)
}

// Close shuts down the HTTP server gracefully.
func (s *Server) Close(ctx context.Context) error {
	return s.srv.Shutdown(ctx)
}

func (s *Server) hostGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != s.addr {
			http.Error(w, "Invalid Host", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) hasValidCookie(r *http.Request) bool {
	c, err := r.Cookie(sessionCookieName)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(c.Value), []byte(s.authToken)) == 1
}

func (s *Server) hasValidBearer(r *http.Request) bool {
	hdr := r.Header.Get("Authorization")
	tok, ok := strings.CutPrefix(hdr, "Bearer ")
	if !ok {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(tok), []byte(s.authToken)) == 1
}

func (s *Server) requireAuth(postOnly bool, fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if postOnly && r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !s.hasValidCookie(r) && !s.hasValidBearer(r) {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		if postOnly && !s.hasValidBearer(r) {
			got := r.Header.Get("X-OpenTether-CSRF")
			if subtle.ConstantTimeCompare([]byte(got), []byte(s.csrfToken)) != 1 {
				http.Error(w, "Invalid CSRF token", http.StatusForbidden)
				return
			}
		}
		fn(w, r)
	}
}

func (s *Server) handleState(w http.ResponseWriter, _ *http.Request) {
	snap := s.ctrl.Snapshot()
	snap.CSRFToken = s.csrfToken
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch, unsub := s.ctrl.Subscribe()
	defer unsub()

	snap := s.ctrl.Snapshot()
	snap.CSRFToken = s.csrfToken
	writeSSE(w, flusher, "state", snap)

	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-ch:
			if msg.Event == "state" {
				if st, ok := msg.Data.(StateSnapshot); ok {
					st.CSRFToken = s.csrfToken
					msg.Data = st
				}
			}
			writeSSE(w, flusher, msg.Event, msg.Data)
		case <-heartbeat.C:
			_, _ = w.Write([]byte(": ping\n\n"))
			flusher.Flush()
		}
	}
}

func (s *Server) handleDevices(w http.ResponseWriter, r *http.Request) {
	devs, err := s.ctrl.RefreshDevices(r.Context())
	resp := map[string]any{"devices": devs}
	if err != nil {
		resp["error"] = err.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleConnectUSB(w http.ResponseWriter, r *http.Request) {
	var opts ConnectUSBOptions
	_ = json.NewDecoder(r.Body).Decode(&opts)
	if err := s.ctrl.ConnectUSB(r.Context(), opts); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleConnectWifi(w http.ResponseWriter, r *http.Request) {
	opts := ConnectWifiOptions{AutoJoin: true}
	_ = json.NewDecoder(r.Body).Decode(&opts)
	if err := s.ctrl.ConnectWifi(r.Context(), opts); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDisconnect(w http.ResponseWriter, _ *http.Request) {
	s.ctrl.Disconnect()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handlePairInvite(w http.ResponseWriter, _ *http.Request) {
	info, err := s.ctrl.GenerateInvite()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handlePairManual(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URI string `json:"uri"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	info, err := s.ctrl.SaveManualPairing(body.URI)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleForget(w http.ResponseWriter, _ *http.Request) {
	if err := s.ctrl.Forget(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleVerbose(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Verbose bool `json:"verbose"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	s.ctrl.SetVerbose(body.Verbose)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleQuit(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	go s.ctrl.RequestQuit()
}

func (s *Server) handleOpen(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !s.hasValidBearer(r) {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	s.ctrl.RequestOpen()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeSSE(w http.ResponseWriter, flusher http.Flusher, event string, data any) {
	b, err := json.Marshal(data)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
	flusher.Flush()
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
