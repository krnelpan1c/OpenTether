// Package window opens the compact ~440x740 OpenTether desktop UI window
// (using an installed Chromium-based browser in chromeless --app mode, or the
// system default browser as a fallback) and coordinates single-instance focus.
package window

import (
	"os"
	"os/exec"
	"path/filepath"
)

// Open launches url in a compact chromeless browser app window (~440x740),
// falling back to the system default browser when no Chromium browser is found.
func Open(url string) error {
	if browser := findChromium(); browser != "" {
		args := []string{
			"--app=" + url,
			"--window-size=440,740",
			"--no-first-run",
			"--no-default-browser-check",
		}
		if dir := profileDir(); dir != "" {
			args = append(args, "--user-data-dir="+dir)
		}
		cmd := exec.Command(browser, args...)
		hideWindow(cmd)
		if err := cmd.Start(); err == nil {
			go func() { _ = cmd.Wait() }()
			return nil
		}
	}
	return openDefaultBrowser(url)
}

func profileDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	p := filepath.Join(dir, "OpenTether", "ui-profile")
	_ = os.MkdirAll(p, 0o700)
	return p
}

func firstExisting(paths []string) string {
	for _, p := range paths {
		if p == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}
