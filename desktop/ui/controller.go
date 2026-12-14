// Package ui implements the desktop web UI controller, hardened localhost
// HTTP/SSE server, and embedded Material 3 Expressive frontend.
package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/krnelpan1c/OpenTether/core/pairing"
	"github.com/krnelpan1c/OpenTether/desktop/adb"
	"github.com/krnelpan1c/OpenTether/desktop/config"
	"github.com/krnelpan1c/OpenTether/desktop/elevate"
	"github.com/krnelpan1c/OpenTether/desktop/ipc"
)

// ConnState describes the high-level connection lifecycle.
type ConnState string

const (
	StateDisconnected ConnState = "disconnected"
	StateElevating    ConnState = "elevating"
	StateConnecting   ConnState = "connecting"
	StateConnected    ConnState = "connected"
	StateError        ConnState = "error"
)

// RatePoint is one 1-second sample for the live throughput sparkline.
type RatePoint struct {
	Up   float64 `json:"up"`
	Down float64 `json:"down"`
}

// StatsSnapshot holds live traffic counters and recent rate history.
type StatsSnapshot struct {
	TCPActive  int64       `json:"tcpActive"`
	UDPFlows   int64       `json:"udpFlows"`
	DNSQueries int64       `json:"dnsQueries"`
	Dropped    int64       `json:"dropped"`
	BytesUp    int64       `json:"bytesUp"`
	BytesDown  int64       `json:"bytesDown"`
	RateUp     float64     `json:"rateUp"`
	RateDown   float64     `json:"rateDown"`
	History    []RatePoint `json:"history"`
}

// SavedWifiInfo summarizes the saved Wi-Fi Direct phone pairing for the UI
// (intentionally omitting the raw token and passphrase).
type SavedWifiInfo struct {
	Name             string `json:"name"`
	SSID             string `json:"ssid"`
	Host             string `json:"host"`
	Port             int    `json:"port"`
	ShortFingerprint string `json:"shortFingerprint"`
}

// InviteInfo holds an active desktop-generated QR invite for the phone to scan.
type InviteInfo struct {
	SSID    string `json:"ssid"`
	URI     string `json:"uri"`
	SVG     string `json:"svg"`
	Waiting bool   `json:"waiting"`
}

// LogEntry is a single structured log line displayed in the UI log drawer.
type LogEntry struct {
	Level   string `json:"level"`
	Time    string `json:"time"`
	Message string `json:"message"`
}

// StateSnapshot is the full JSON state delivered to the web UI.
type StateSnapshot struct {
	State          ConnState      `json:"state"`
	Mode           string         `json:"mode"`
	Phone          string         `json:"phone"`
	IPv6           bool           `json:"ipv6"`
	Adapter        string         `json:"adapter"`
	Fingerprint    string         `json:"fingerprint"`
	Error          string         `json:"error"`
	ErrorKind      string         `json:"errorKind"`
	Stats          StatsSnapshot  `json:"stats"`
	SavedWifi      *SavedWifiInfo `json:"savedWifi"`
	Invite         *InviteInfo    `json:"invite"`
	ADBFound       bool           `json:"adbFound"`
	ADBError       string         `json:"adbError"`
	Devices        []adb.Device   `json:"devices"`
	Logs           []LogEntry     `json:"logs"`
	Privileged     bool           `json:"privileged"`
	PromptlessHint string         `json:"promptlessHint"`
	Platform       string         `json:"platform"`
	Version        string         `json:"version"`
	Verbose        bool           `json:"verbose"`
	CSRFToken      string         `json:"csrfToken,omitempty"`
}

// ControllerConfig configures Controller.
type ControllerConfig struct {
	Store       *config.Store
	Version     string
	WorkerExe   string
	SpawnWorker func(ctx context.Context, workerExe, handoffPath string) error
	OnTray      func(state ConnState, tooltip string)
	OnOpen      func()
	OnQuit      func()
}

// Controller coordinates connection state, elevated worker sessions, adb
// discovery, desktop QR invites, and SSE subscribers.
type Controller struct {
	cfg ControllerConfig

	mu             sync.Mutex
	state          ConnState
	mode           string
	phone          string
	ipv6           bool
	adapter        string
	fingerprint    string
	errMsg         string
	errKind        string
	verbose        bool
	session        *ipc.Session
	activeInvite   *pairing.Invite
	inviteSVG      string
	inviteWaiting  bool
	adbPath        string
	adbFound       bool
	adbErr         string
	devices        []adb.Device
	stats          StatsSnapshot
	lastStats      ipc.Stats
	lastStatsAt    time.Time
	hasLastStats   bool
	logs           []LogEntry
	subs           map[chan SSEMessage]struct{}
	closed         bool
}

// SSEMessage is pushed to connected web UI clients.
type SSEMessage struct {
	Event string
	Data  any
}

// NewController creates a Controller ready to serve UI requests.
func NewController(cfg ControllerConfig) *Controller {
	if cfg.SpawnWorker == nil {
		cfg.SpawnWorker = elevate.StartWorker
	}
	if cfg.WorkerExe == "" {
		cfg.WorkerExe, _ = elevate.FindWorkerExecutable()
	}
	c := &Controller{
		cfg:   cfg,
		state: StateDisconnected,
		mode:  "usb",
		subs:  make(map[chan SSEMessage]struct{}),
		stats: StatsSnapshot{History: make([]RatePoint, 0, 60)},
	}
	return c
}

// Snapshot returns a thread-safe copy of the full UI state.
func (c *Controller) Snapshot() StateSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshotLocked()
}

func (c *Controller) snapshotLocked() StateSnapshot {
	var saved *SavedWifiInfo
	if c.cfg.Store != nil {
		if w := c.cfg.Store.Wifi(); w != nil {
			saved = &SavedWifiInfo{
				Name:             w.Name,
				SSID:             w.SSID,
				Host:             w.Host,
				Port:             w.Port,
				ShortFingerprint: shortFingerprint(w.Fingerprint),
			}
		}
	}
	var inv *InviteInfo
	if c.activeInvite != nil {
		inv = &InviteInfo{
			SSID:    c.activeInvite.SSID,
			URI:     c.activeInvite.URI(),
			SVG:     c.inviteSVG,
			Waiting: c.inviteWaiting,
		}
	}
	hist := make([]RatePoint, len(c.stats.History))
	copy(hist, c.stats.History)
	statsCopy := c.stats
	statsCopy.History = hist

	devs := make([]adb.Device, len(c.devices))
	copy(devs, c.devices)

	logs := make([]LogEntry, len(c.logs))
	copy(logs, c.logs)

	return StateSnapshot{
		State:          c.state,
		Mode:           c.mode,
		Phone:          c.phone,
		IPv6:           c.ipv6,
		Adapter:        c.adapter,
		Fingerprint:    c.fingerprint,
		Error:          c.errMsg,
		ErrorKind:      c.errKind,
		Stats:          statsCopy,
		SavedWifi:      saved,
		Invite:         inv,
		ADBFound:       c.adbFound,
		ADBError:       c.adbErr,
		Devices:        devs,
		Logs:           logs,
		Privileged:     elevate.IsPrivileged(c.cfg.WorkerExe),
		PromptlessHint: elevate.PromptlessHint(c.cfg.WorkerExe),
		Platform:       runtime.GOOS,
		Version:        c.cfg.Version,
		Verbose:        c.verbose,
	}
}

// Subscribe registers an SSE subscriber channel.
func (c *Controller) Subscribe() (chan SSEMessage, func()) {
	ch := make(chan SSEMessage, 32)
	c.mu.Lock()
	c.subs[ch] = struct{}{}
	c.mu.Unlock()
	return ch, func() {
		c.mu.Lock()
		delete(c.subs, ch)
		c.mu.Unlock()
	}
}

// ActiveSubscribers reports how many web UI windows/tabs are currently open.
func (c *Controller) ActiveSubscribers() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.subs)
}

func (c *Controller) broadcastLocked(msg SSEMessage) {
	for ch := range c.subs {
		select {
		case ch <- msg:
		default:
		}
	}
}

func (c *Controller) notifyStateLocked() {
	snap := c.snapshotLocked()
	c.broadcastLocked(SSEMessage{Event: "state", Data: snap})
	if c.cfg.OnTray != nil {
		go c.cfg.OnTray(snap.State, c.trayTooltipLocked())
	}
}

func (c *Controller) trayTooltipLocked() string {
	switch c.state {
	case StateConnected:
		if c.phone != "" {
			return "OpenTether — Connected to " + c.phone
		}
		return "OpenTether — Connected"
	case StateElevating:
		return "OpenTether — Waiting for administrator permission"
	case StateConnecting:
		if c.inviteWaiting {
			return "OpenTether — Waiting for phone to scan QR"
		}
		return "OpenTether — Connecting…"
	case StateError:
		return "OpenTether — Error"
	default:
		return "OpenTether — Disconnected"
	}
}

func (c *Controller) appendLogLocked(level, ts, msg string) {
	if ts == "" {
		ts = time.Now().Format("15:04:05")
	}
	entry := LogEntry{Level: level, Time: ts, Message: msg}
	if len(c.logs) >= 300 {
		copy(c.logs, c.logs[1:])
		c.logs[len(c.logs)-1] = entry
	} else {
		c.logs = append(c.logs, entry)
	}
	c.broadcastLocked(SSEMessage{Event: "log", Data: entry})
}

// RefreshDevices runs `adb devices` under the unprivileged user account so
// `~/.android/adbkey` is always used.
func (c *Controller) RefreshDevices(ctx context.Context) ([]adb.Device, error) {
	adbPath, err := adb.Find()
	if err != nil {
		c.mu.Lock()
		c.adbPath = ""
		c.adbFound = false
		c.adbErr = err.Error()
		c.devices = nil
		c.notifyStateLocked()
		c.mu.Unlock()
		return nil, err
	}
	dctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	devs, derr := adb.Client{Path: adbPath}.Devices(dctx)
	c.mu.Lock()
	c.adbPath = adbPath
	c.adbFound = true
	if derr != nil {
		c.adbErr = derr.Error()
		c.devices = nil
	} else {
		c.adbErr = ""
		c.devices = devs
	}
	c.notifyStateLocked()
	c.mu.Unlock()
	return devs, derr
}

// GenerateInvite creates a fresh offline desktop QR invite for Wi-Fi Direct
// pairing without triggering elevation yet.
func (c *Controller) GenerateInvite() (*InviteInfo, error) {
	inv := pairing.NewInvite(hostname())
	svg, err := pairing.RenderSVG(inv.URI())
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.activeInvite = &inv
	c.inviteSVG = svg
	c.inviteWaiting = false
	info := &InviteInfo{SSID: inv.SSID, URI: inv.URI(), SVG: svg, Waiting: false}
	c.notifyStateLocked()
	c.mu.Unlock()
	return info, nil
}

// SaveManualPairing validates and stores a phone-generated `opentether://pair`
// URI (manual / CLI fallback).
func (c *Controller) SaveManualPairing(uri string) (*SavedWifiInfo, error) {
	p, err := pairing.Parse(uri)
	if err != nil {
		return nil, err
	}
	if c.cfg.Store != nil {
		if err := c.cfg.Store.SetWifi(p); err != nil {
			return nil, err
		}
	}
	c.mu.Lock()
	c.activeInvite = nil
	c.inviteSVG = ""
	c.inviteWaiting = false
	c.appendLogLocked("info", "", fmt.Sprintf("saved Wi-Fi pairing for %s (%s)", p.Name, p.SSID))
	c.notifyStateLocked()
	c.mu.Unlock()
	return &SavedWifiInfo{
		Name:             p.Name,
		SSID:             p.SSID,
		Host:             p.Host,
		Port:             p.Port,
		ShortFingerprint: shortFingerprint(p.Fingerprint),
	}, nil
}

// SetVerbose toggles debug logging for the next worker session.
func (c *Controller) SetVerbose(v bool) {
	c.mu.Lock()
	c.verbose = v
	c.notifyStateLocked()
	c.mu.Unlock()
}

// Forget clears all stored certificate pins and Wi-Fi pairings.
func (c *Controller) Forget() error {
	if c.cfg.Store != nil {
		if err := c.cfg.Store.Forget(); err != nil {
			return err
		}
	}
	c.mu.Lock()
	c.errKind = ""
	c.appendLogLocked("info", "", "forgot all paired phones")
	c.notifyStateLocked()
	c.mu.Unlock()
	return nil
}

// ConnectUSBOptions configures a USB (or dev stream / experimental AOA) start.
type ConnectUSBOptions struct {
	Serial          string `json:"serial"`
	Endpoint        string `json:"endpoint"`
	ExperimentalAOA bool   `json:"experimentalAOA"`
}

// ConnectUSB starts a USB tunnel via the elevated worker.
func (c *Controller) ConnectUSB(ctx context.Context, opts ConnectUSBOptions) error {
	req := ipc.Request{Mode: ipc.ModeUSB, Serial: strings.TrimSpace(opts.Serial)}
	adbPath := ""
	switch {
	case strings.TrimSpace(opts.Endpoint) != "":
		req.Mode = ipc.ModeStream
		req.Endpoint = strings.TrimSpace(opts.Endpoint)
	case opts.ExperimentalAOA:
		req.Mode = ipc.ModeAOA
	default:
		p, err := adb.Find()
		if err != nil {
			return err
		}
		adbPath = p
		// Ensure adb server is running under the normal desktop user so
		// ~/.android/adbkey is used instead of root/Administrator's key.
		dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, _ = adb.Client{Path: p}.Devices(dctx)
		cancel()
	}
	return c.startWorker(ctx, req, adbPath, false)
}

// ConnectWifiOptions configures a Wi-Fi Direct connection or QR invite wait.
type ConnectWifiOptions struct {
	UseInvite bool `json:"useInvite"`
	AutoJoin  bool `json:"autoJoin"`
}

// ConnectWifi starts a Wi-Fi Direct tunnel using either the active desktop QR
// invite or the previously saved phone pairing.
func (c *Controller) ConnectWifi(ctx context.Context, opts ConnectWifiOptions) error {
	c.mu.Lock()
	var p pairing.Pairing
	waitingInvite := false
	if opts.UseInvite {
		if c.activeInvite == nil {
			inv := pairing.NewInvite(hostname())
			svg, err := pairing.RenderSVG(inv.URI())
			if err != nil {
				c.mu.Unlock()
				return err
			}
			c.activeInvite = &inv
			c.inviteSVG = svg
		}
		p = c.activeInvite.ToPairing("", "", "")
		waitingInvite = true
	} else if c.cfg.Store != nil && c.cfg.Store.Wifi() != nil {
		p = *c.cfg.Store.Wifi()
	} else {
		c.mu.Unlock()
		return errors.New("no phone paired yet — generate a QR code and scan it on your phone")
	}
	c.mu.Unlock()

	req := ipc.Request{
		Mode:     ipc.ModeWifi,
		Pairing:  &p,
		AutoJoin: opts.AutoJoin,
	}
	return c.startWorker(ctx, req, "", waitingInvite)
}

func (c *Controller) startWorker(ctx context.Context, req ipc.Request, adbPath string, waitingInvite bool) error {
	// Stop any active session first.
	c.Disconnect()

	workerExe := c.cfg.WorkerExe
	if workerExe == "" {
		var err error
		workerExe, err = elevate.FindWorkerExecutable()
		if err != nil {
			return err
		}
		c.cfg.WorkerExe = workerExe
	}

	var pins map[string]string
	if c.cfg.Store != nil {
		pins = c.cfg.Store.Pins()
	}

	c.mu.Lock()
	req.Verbose = c.verbose
	c.mode = string(req.Mode)
	c.phone = ""
	c.ipv6 = false
	c.adapter = ""
	c.fingerprint = ""
	c.errMsg = ""
	c.errKind = ""
	c.inviteWaiting = waitingInvite
	c.hasLastStats = false
	c.stats = StatsSnapshot{History: make([]RatePoint, 0, 60)}
	if elevate.IsPrivileged(workerExe) {
		c.state = StateConnecting
	} else {
		c.state = StateElevating
	}
	c.appendLogLocked("info", "", fmt.Sprintf("starting %s connection...", req.Mode))
	c.notifyStateLocked()
	c.mu.Unlock()

	var sess *ipc.Session
	var err error
	sess, err = ipc.NewSession(req, pins, adbPath, hostname(), ipc.Callbacks{
		OnStatus: func(ev ipc.Event) {
			c.handleWorkerStatus(sess, ev)
		},
		OnStats: func(st ipc.Stats) {
			c.handleWorkerStats(sess, st)
		},
		OnLog: func(level, ts, msg string) {
			c.mu.Lock()
			if c.session == sess {
				c.appendLogLocked(level, ts, msg)
			}
			c.mu.Unlock()
		},
		OnPin: func(key, fp string) {
			if c.cfg.Store != nil {
				_ = c.cfg.Store.SetPin(key, fp)
			}
		},
		OnWifiPaired: func(p pairing.Pairing) {
			if c.cfg.Store != nil {
				_ = c.cfg.Store.SetWifi(p)
			}
			c.mu.Lock()
			c.activeInvite = nil
			c.inviteSVG = ""
			c.inviteWaiting = false
			c.appendLogLocked("info", "", fmt.Sprintf("paired with %s (%s)", p.Name, shortFingerprint(p.Fingerprint)))
			c.notifyStateLocked()
			c.mu.Unlock()
		},
		OnStopped: func(stopErr error) {
			c.handleWorkerStopped(sess, stopErr)
		},
	})
	if err != nil {
		c.failStart(err)
		return err
	}

	c.mu.Lock()
	c.session = sess
	c.mu.Unlock()

	if err := c.cfg.SpawnWorker(ctx, workerExe, sess.HandoffPath()); err != nil {
		sess.Stop()
		if errors.Is(err, elevate.ErrCancelled) {
			c.mu.Lock()
			if c.session == sess {
				c.session = nil
				c.state = StateDisconnected
				c.inviteWaiting = false
				c.appendLogLocked("info", "", "administrator prompt cancelled")
				c.notifyStateLocked()
			}
			c.mu.Unlock()
			return err
		}
		c.failStart(err)
		return err
	}

	// Wait asynchronously for worker hello so HTTP request returns promptly
	// while the user clicks through UAC / pkexec / macOS Touch ID.
	go func() {
		wctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		if err := sess.WaitConnected(wctx); err != nil {
			c.mu.Lock()
			if c.session == sess && c.state == StateElevating {
				c.session = nil
				c.state = StateError
				c.errMsg = "Tunnel worker did not connect: " + err.Error()
				c.inviteWaiting = false
				c.appendLogLocked("error", "", c.errMsg)
				c.notifyStateLocked()
			}
			c.mu.Unlock()
			return
		}
		c.mu.Lock()
		if c.session == sess && c.state == StateElevating {
			c.state = StateConnecting
			c.notifyStateLocked()
		}
		c.mu.Unlock()
	}()

	return nil
}

func (c *Controller) failStart(err error) {
	c.mu.Lock()
	c.session = nil
	c.state = StateError
	c.errMsg = err.Error()
	c.inviteWaiting = false
	c.appendLogLocked("error", "", err.Error())
	c.notifyStateLocked()
	c.mu.Unlock()
}

func (c *Controller) handleWorkerStatus(sess *ipc.Session, ev ipc.Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session != sess {
		return
	}
	if ev.Adapter != "" {
		c.adapter = ev.Adapter
	}
	if ev.Fingerprint != "" {
		c.fingerprint = ev.Fingerprint
	}
	switch {
	case ev.Connected:
		c.state = StateConnected
		c.phone = ev.Phone
		c.ipv6 = ev.IPv6
		c.errMsg = ""
		c.errKind = ""
		c.inviteWaiting = false
		c.appendLogLocked("info", "", fmt.Sprintf("connected to %s", ev.Phone))
	case ev.Err != "":
		c.errMsg = ev.Err
		c.errKind = ev.ErrKind
		if ev.ErrKind == "fingerprint_mismatch" {
			c.state = StateError
		} else {
			c.state = StateConnecting
		}
	default:
		if c.state == StateElevating {
			c.state = StateConnecting
		}
	}
	c.notifyStateLocked()
}

func (c *Controller) handleWorkerStats(sess *ipc.Session, st ipc.Stats) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session != sess {
		return
	}
	now := time.Now()
	var upRate, downRate float64
	if c.hasLastStats {
		secs := now.Sub(c.lastStatsAt).Seconds()
		if secs > 0 {
			if d := st.BytesUp - c.lastStats.BytesUp; d > 0 {
				upRate = float64(d) / secs
			}
			if d := st.BytesDown - c.lastStats.BytesDown; d > 0 {
				downRate = float64(d) / secs
			}
		}
	}
	c.lastStats = st
	c.lastStatsAt = now
	c.hasLastStats = true

	hist := append(c.stats.History, RatePoint{Up: upRate, Down: downRate})
	if len(hist) > 60 {
		hist = hist[len(hist)-60:]
	}
	c.stats = StatsSnapshot{
		TCPActive:  st.TCPActive,
		UDPFlows:   st.UDPFlows,
		DNSQueries: st.DNSQueries,
		Dropped:    st.Dropped,
		BytesUp:    st.BytesUp,
		BytesDown:  st.BytesDown,
		RateUp:     upRate,
		RateDown:   downRate,
		History:    hist,
	}
	c.broadcastLocked(SSEMessage{Event: "stats", Data: c.stats})
}

func (c *Controller) handleWorkerStopped(sess *ipc.Session, stopErr error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session != sess {
		return
	}
	c.session = nil
	c.adapter = ""
	c.phone = ""
	c.ipv6 = false
	c.inviteWaiting = false
	if stopErr != nil {
		c.state = StateError
		c.errMsg = stopErr.Error()
		c.appendLogLocked("error", "", "stopped with error: "+stopErr.Error())
	} else {
		c.state = StateDisconnected
		c.errMsg = ""
		c.errKind = ""
		c.appendLogLocked("info", "", "disconnected; network settings restored")
	}
	c.notifyStateLocked()
}

// Disconnect cleanly stops any running tunnel worker and waits briefly for it
// to tear down the virtual adapter.
func (c *Controller) Disconnect() {
	c.mu.Lock()
	sess := c.session
	c.session = nil
	c.inviteWaiting = false
	if sess != nil {
		c.state = StateDisconnected
		c.phone = ""
		c.adapter = ""
		c.ipv6 = false
		c.errMsg = ""
		c.errKind = ""
		c.appendLogLocked("info", "", "stopping connection...")
		c.notifyStateLocked()
	}
	c.mu.Unlock()

	if sess != nil {
		sess.Stop()
		select {
		case <-sess.Done():
		case <-time.After(6 * time.Second):
		}
	}
}

// RequestOpen asks the host launcher to show/focus the UI window.
func (c *Controller) RequestOpen() {
	if c.cfg.OnOpen != nil {
		go c.cfg.OnOpen()
	}
}

// RequestQuit disconnects cleanly and asks the application to exit.
func (c *Controller) RequestQuit() {
	c.Disconnect()
	if c.cfg.OnQuit != nil {
		go c.cfg.OnQuit()
	}
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "computer"
	}
	return h
}

func shortFingerprint(fp string) string {
	fp = strings.ToUpper(fp)
	if len(fp) < 12 {
		return fp
	}
	return fp[0:4] + "-" + fp[4:8] + "-" + fp[8:12]
}
