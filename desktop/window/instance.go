package window

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

type instanceInfo struct {
	PID   int    `json:"pid"`
	Addr  string `json:"addr"`
	Token string `json:"token"`
}

// InstanceLockPath returns the per-user single-instance state file path.
func InstanceLockPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "OpenTether", "ui-instance.json"), nil
}

// TryWakeExisting checks if another opentether-ui instance is already running
// at path and asks it to reopen/focus its window. Returns true if an existing
// instance answered.
func TryWakeExisting(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var info instanceInfo
	if err := json.Unmarshal(b, &info); err != nil || info.Addr == "" || info.Token == "" {
		return false
	}
	req, err := http.NewRequest(http.MethodPost, "http://"+info.Addr+"/api/open", nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+info.Token)
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// RegisterInstance writes addr and token to path and returns a cleanup func
// that removes path only if it still points to this instance.
func RegisterInstance(path, addr, token string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return func() {}, err
	}
	raw, err := json.Marshal(instanceInfo{PID: os.Getpid(), Addr: addr, Token: token})
	if err != nil {
		return func() {}, err
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return func() {}, err
	}
	return func() {
		if b, err := os.ReadFile(path); err == nil {
			var cur instanceInfo
			if json.Unmarshal(b, &cur) == nil && cur.Addr == addr && cur.Token == token {
				_ = os.Remove(path)
			}
		}
	}, nil
}
