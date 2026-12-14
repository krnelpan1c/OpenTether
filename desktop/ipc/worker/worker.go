// Package worker implements the privileged `opentether _worker` process.
// Keeping it in its own subpackage ensures opentether-ui does not link gVisor,
// quic-go, or wireguard/tun.
package worker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/krnelpan1c/OpenTether/core/netstack"
	"github.com/krnelpan1c/OpenTether/core/pairing"
	"github.com/krnelpan1c/OpenTether/core/session"
	"github.com/krnelpan1c/OpenTether/desktop/adb"
	"github.com/krnelpan1c/OpenTether/desktop/app"
	"github.com/krnelpan1c/OpenTether/desktop/ipc"
)

// Run executes the privileged tunnel worker specified by handoffPath.
// It removes handoffPath immediately after reading, authenticates back to the
// UI over loopback TCP, and cancels the tunnel immediately if the UI asks to
// stop or disconnects.
func Run(ctx context.Context, handoffPath string) error {
	raw, err := os.ReadFile(handoffPath)
	_ = os.Remove(handoffPath)
	if err != nil {
		return fmt.Errorf("read handoff file: %w", err)
	}
	var h ipc.Handoff
	if err := json.Unmarshal(raw, &h); err != nil {
		return fmt.Errorf("parse handoff file: %w", err)
	}

	var d net.Dialer
	dctx, dcancel := context.WithTimeout(ctx, 10*time.Second)
	conn, err := d.DialContext(dctx, "tcp", h.Addr)
	dcancel()
	if err != nil {
		return fmt.Errorf("connect to UI IPC %s: %w", h.Addr, err)
	}
	defer conn.Close()

	w := &workerConn{conn: conn}
	if err := w.send(ipc.Event{Type: "hello", Token: h.Token, PID: os.Getpid()}); err != nil {
		return err
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Watch UI commands; EOF (UI crash/exit) cancels the tunnel immediately so
	// no virtual adapter or routes are ever left behind.
	go func() {
		sc := bufio.NewScanner(conn)
		for sc.Scan() {
			var cmd ipc.Command
			if err := json.Unmarshal(sc.Bytes(), &cmd); err == nil && cmd.Type == "stop" {
				cancel()
				return
			}
		}
		cancel()
	}()

	level := slog.LevelInfo
	if h.Request.Verbose {
		level = slog.LevelDebug
	}
	log := slog.New(&ipcLogHandler{w: w, level: level})
	slog.SetDefault(log)

	link, err := buildLink(h, log)
	if err != nil {
		_ = w.send(ipc.Event{Type: "stopped", Err: err.Error()})
		return err
	}

	store := newWorkerPinStore(h.Pins, w)
	runErr := app.Run(runCtx, app.Options{
		Link:          link,
		Store:         store,
		ClientName:    h.ClientName,
		Logger:        log,
		StatsInterval: time.Second,
		OnStatus: func(s app.Status) {
			ev := ipc.Event{
				Type:        "status",
				Connected:   s.Connected,
				Phone:       s.Phone,
				IPv6:        s.IPv6,
				Adapter:     s.Adapter,
				Fingerprint: s.Fingerprint,
				Pairing:     s.Pairing,
			}
			if s.Err != nil {
				ev.Err = s.Err.Error()
				if errors.Is(s.Err, session.ErrFingerprintMismatch) {
					ev.ErrKind = "fingerprint_mismatch"
				}
			}
			_ = w.send(ev)
		},
		Stats: func(st netstack.Stats) {
			_ = w.send(ipc.Event{Type: "stats", Stats: &ipc.Stats{
				TCPActive:  st.TCPActive,
				UDPFlows:   st.UDPFlows,
				DNSQueries: st.DNSQueries,
				Dropped:    st.Dropped,
				BytesUp:    st.BytesUp,
				BytesDown:  st.BytesDown,
			}})
		},
	})

	var errStr string
	if runErr != nil && !errors.Is(runErr, context.Canceled) {
		errStr = runErr.Error()
	}
	_ = w.send(ipc.Event{Type: "stopped", Err: errStr})
	return runErr
}

func buildLink(h ipc.Handoff, log *slog.Logger) (app.Link, error) {
	switch h.Request.Mode {
	case ipc.ModeUSB:
		adbPath := h.ADBPath
		if adbPath == "" {
			var err error
			adbPath, err = adb.Find()
			if err != nil {
				return nil, err
			}
		}
		return &app.USBLink{ADB: adb.Client{Path: adbPath}, Serial: h.Request.Serial}, nil
	case ipc.ModeWifi:
		if h.Request.Pairing == nil {
			return nil, errors.New("missing Wi-Fi pairing details")
		}
		return &app.WifiLink{
			Pairing:  *h.Request.Pairing,
			AutoJoin: h.Request.AutoJoin,
			Log:      log,
		}, nil
	case ipc.ModeAOA:
		return &app.AOALink{Log: log}, nil
	case ipc.ModeStream:
		if h.Request.Endpoint == "" {
			return nil, errors.New("missing relay endpoint")
		}
		return &app.StreamLink{Addr: h.Request.Endpoint}, nil
	default:
		return nil, fmt.Errorf("unknown connection mode %q", h.Request.Mode)
	}
}

type workerConn struct {
	mu   sync.Mutex
	conn net.Conn
}

func (w *workerConn) send(ev ipc.Event) error {
	line, err := ipc.EncodeLine(ev)
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err = w.conn.Write(line)
	_ = w.conn.SetWriteDeadline(time.Time{})
	return err
}

type workerPinStore struct {
	mu   sync.Mutex
	pins map[string]string
	w    *workerConn
}

func newWorkerPinStore(initial map[string]string, w *workerConn) *workerPinStore {
	m := make(map[string]string, len(initial))
	for k, v := range initial {
		m[k] = v
	}
	return &workerPinStore{pins: m, w: w}
}

func (s *workerPinStore) Pin(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pins[key]
}

func (s *workerPinStore) SetPin(key, fp string) error {
	s.mu.Lock()
	s.pins[key] = fp
	s.mu.Unlock()
	return s.w.send(ipc.Event{Type: "pin", PinKey: key, PinValue: fp})
}

func (s *workerPinStore) SetWifi(p pairing.Pairing) error {
	cp := p
	return s.w.send(ipc.Event{Type: "wifi_paired", Pairing: &cp})
}

type ipcLogHandler struct {
	w     *workerConn
	level slog.Level
	attrs []slog.Attr
}

func (h *ipcLogHandler) Enabled(_ context.Context, l slog.Level) bool { return l >= h.level }

func (h *ipcLogHandler) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString(r.Message)
	for _, a := range h.attrs {
		fmt.Fprintf(&b, " %s=%v", a.Key, a.Value)
	}
	r.Attrs(func(a slog.Attr) bool {
		fmt.Fprintf(&b, " %s=%v", a.Key, a.Value)
		return true
	})
	ts := r.Time
	if ts.IsZero() {
		ts = time.Now()
	}
	_ = h.w.send(ipc.Event{
		Type:    "log",
		Level:   strings.ToLower(r.Level.String()),
		Time:    ts.Format("15:04:05"),
		Message: b.String(),
	})
	return nil
}

func (h *ipcLogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	cp := append(append([]slog.Attr(nil), h.attrs...), attrs...)
	return &ipcLogHandler{w: h.w, level: h.level, attrs: cp}
}

func (h *ipcLogHandler) WithGroup(_ string) slog.Handler { return h }
