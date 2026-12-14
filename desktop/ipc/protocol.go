// Package ipc implements the authenticated loopback control channel between
// the unprivileged desktop UI (opentether-ui) and the elevated tunnel worker
// (opentether _worker).
package ipc

import (
	"encoding/json"

	"github.com/krnelpan1c/OpenTether/core/pairing"
)

// Mode identifies the transport link requested by the UI.
type Mode string

const (
	ModeUSB    Mode = "usb"
	ModeWifi   Mode = "wifi"
	ModeAOA    Mode = "aoa"
	ModeStream Mode = "stream"
)

// Stats mirrors netstack.Stats without importing gVisor into the UI binary.
type Stats struct {
	TCPActive  int64 `json:"tcpActive"`
	UDPFlows   int64 `json:"udpFlows"`
	DNSQueries int64 `json:"dnsQueries"`
	Dropped    int64 `json:"dropped"`
	BytesUp    int64 `json:"bytesUp"`
	BytesDown  int64 `json:"bytesDown"`
}

// Request describes the tunnel session the worker should run.
type Request struct {
	Mode     Mode             `json:"mode"`
	Serial   string           `json:"serial,omitempty"`
	Endpoint string           `json:"endpoint,omitempty"`
	Pairing  *pairing.Pairing `json:"pairing,omitempty"`
	AutoJoin bool             `json:"autoJoin,omitempty"`
	Verbose  bool             `json:"verbose,omitempty"`
}

// Handoff is written to a short-lived 0600 temp file by the unprivileged UI
// and read (then immediately deleted) by the elevated worker. Passing it via
// file avoids leaking the IPC secret or Wi-Fi passphrase in process listings.
type Handoff struct {
	Addr       string            `json:"addr"`
	Token      string            `json:"token"`
	ADBPath    string            `json:"adbPath,omitempty"`
	ClientName string            `json:"clientName"`
	Pins       map[string]string `json:"pins,omitempty"`
	Request    Request           `json:"request"`
}

// Event is sent from the elevated worker to the UI as newline-delimited JSON.
type Event struct {
	Type string `json:"type"`

	// hello
	Token string `json:"token,omitempty"`
	PID   int    `json:"pid,omitempty"`

	// status
	Connected   bool   `json:"connected,omitempty"`
	Phone       string `json:"phone,omitempty"`
	IPv6        bool   `json:"ipv6,omitempty"`
	Adapter     string `json:"adapter,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Err         string `json:"err,omitempty"`
	ErrKind     string `json:"errKind,omitempty"`

	// stats
	Stats *Stats `json:"stats,omitempty"`

	// log
	Level   string `json:"level,omitempty"`
	Time    string `json:"time,omitempty"`
	Message string `json:"message,omitempty"`

	// pin
	PinKey   string `json:"pinKey,omitempty"`
	PinValue string `json:"pinValue,omitempty"`

	// wifi_paired
	Pairing *pairing.Pairing `json:"pairing,omitempty"`
}

// Command is sent from the UI to the elevated worker.
type Command struct {
	Type string `json:"type"`
}

// EncodeLine marshals v as a single newline-terminated JSON line.
func EncodeLine(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
