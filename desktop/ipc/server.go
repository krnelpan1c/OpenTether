package ipc

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"github.com/krnelpan1c/OpenTether/core/pairing"
)

// Callbacks receive events streamed from the worker.
type Callbacks struct {
	OnStatus     func(Event)
	OnStats      func(Stats)
	OnLog        func(level, ts, msg string)
	OnPin        func(key, fingerprint string)
	OnWifiPaired func(pairing.Pairing)
	OnStopped    func(err error)
}

// Session manages one elevated worker connection on the UI side.
type Session struct {
	ln          net.Listener
	token       string
	handoffPath string
	cb          Callbacks

	mu        sync.Mutex
	conn      net.Conn
	connected chan struct{}
	done      chan struct{}
	stopOnce  sync.Once
	finalErr  error
}

// NewSession opens an ephemeral loopback listener and writes a 0600 handoff
// file ready to pass to `opentether _worker --handoff <path>`.
func NewSession(req Request, pins map[string]string, adbPath, clientName string, cb Callbacks) (*Session, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("open worker IPC listener: %w", err)
	}
	tokBytes := make([]byte, 32)
	if _, err := rand.Read(tokBytes); err != nil {
		ln.Close()
		return nil, err
	}
	token := hex.EncodeToString(tokBytes)

	h := Handoff{
		Addr:       ln.Addr().String(),
		Token:      token,
		ADBPath:    adbPath,
		ClientName: clientName,
		Pins:       pins,
		Request:    req,
	}
	raw, err := json.Marshal(h)
	if err != nil {
		ln.Close()
		return nil, err
	}
	f, err := os.CreateTemp("", "opentether-handoff-*.json")
	if err != nil {
		ln.Close()
		return nil, fmt.Errorf("create handoff file: %w", err)
	}
	handoffPath := f.Name()
	if err := os.Chmod(handoffPath, 0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(handoffPath)
		ln.Close()
		return nil, err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(handoffPath)
		ln.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(handoffPath)
		ln.Close()
		return nil, err
	}

	s := &Session{
		ln:          ln,
		token:       token,
		handoffPath: handoffPath,
		cb:          cb,
		connected:   make(chan struct{}),
		done:        make(chan struct{}),
	}
	go s.acceptLoop()
	return s, nil
}

// HandoffPath returns the path to the temporary handoff file.
func (s *Session) HandoffPath() string { return s.handoffPath }

// WaitConnected waits until the elevated worker authenticates over IPC, or
// until ctx expires / the session ends.
func (s *Session) WaitConnected(ctx context.Context) error {
	select {
	case <-s.connected:
		return nil
	case <-s.done:
		if err := s.Err(); err != nil {
			return err
		}
		return errors.New("worker exited before connecting")
	case <-ctx.Done():
		s.Stop()
		return ctx.Err()
	}
}

// Done closes when the worker session has completely ended.
func (s *Session) Done() <-chan struct{} { return s.done }

// Err returns the worker's final error after Done closes.
func (s *Session) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.finalErr
}

// Stop asks the worker to stop cleanly and closes the listener.
func (s *Session) Stop() {
	s.stopOnce.Do(func() {
		_ = s.ln.Close()
		_ = os.Remove(s.handoffPath)
		s.mu.Lock()
		c := s.conn
		s.mu.Unlock()
		if c != nil {
			if line, err := EncodeLine(Command{Type: "stop"}); err == nil {
				_ = c.SetWriteDeadline(time.Now().Add(2 * time.Second))
				_, _ = c.Write(line)
				_ = c.SetWriteDeadline(time.Time{})
			}
			// Give the worker a short window to tear down routes cleanly
			// before forcing the connection closed.
			go func() {
				select {
				case <-s.done:
				case <-time.After(5 * time.Second):
					_ = c.Close()
				}
			}()
		}
	})
}

func (s *Session) acceptLoop() {
	defer func() {
		_ = s.ln.Close()
		_ = os.Remove(s.handoffPath)
		close(s.done)
		if s.cb.OnStopped != nil {
			s.cb.OnStopped(s.Err())
		}
	}()

	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		if err := s.authenticate(c); err != nil {
			_ = c.Close()
			continue
		}
		_ = s.ln.Close()
		s.mu.Lock()
		s.conn = c
		s.mu.Unlock()
		close(s.connected)
		s.readLoop(c)
		return
	}
}

func (s *Session) authenticate(c net.Conn) error {
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	defer c.SetReadDeadline(time.Time{})
	r := bufio.NewReaderSize(c, 64<<10)
	line, err := r.ReadBytes('\n')
	if err != nil {
		return err
	}
	var ev Event
	if err := json.Unmarshal(line, &ev); err != nil {
		return err
	}
	if ev.Type != "hello" || subtle.ConstantTimeCompare([]byte(ev.Token), []byte(s.token)) != 1 {
		return errors.New("unauthorized worker")
	}
	return nil
}

func (s *Session) readLoop(c net.Conn) {
	defer c.Close()
	sc := bufio.NewScanner(c)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var ev Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			continue
		}
		switch ev.Type {
		case "status":
			if s.cb.OnStatus != nil {
				s.cb.OnStatus(ev)
			}
		case "stats":
			if ev.Stats != nil && s.cb.OnStats != nil {
				s.cb.OnStats(*ev.Stats)
			}
		case "log":
			if s.cb.OnLog != nil {
				s.cb.OnLog(ev.Level, ev.Time, ev.Message)
			}
		case "pin":
			if s.cb.OnPin != nil && ev.PinKey != "" && ev.PinValue != "" {
				s.cb.OnPin(ev.PinKey, ev.PinValue)
			}
		case "wifi_paired":
			if s.cb.OnWifiPaired != nil && ev.Pairing != nil {
				s.cb.OnWifiPaired(*ev.Pairing)
			}
		case "stopped":
			if ev.Err != "" {
				s.mu.Lock()
				s.finalErr = errors.New(ev.Err)
				s.mu.Unlock()
			}
			return
		}
	}
}
