//go:build linux

package window

import "os/exec"

func findChromium() string {
	for _, bin := range []string{
		"chromium",
		"chromium-browser",
		"google-chrome",
		"google-chrome-stable",
		"microsoft-edge",
		"microsoft-edge-stable",
		"brave-browser",
		"vivaldi",
		"vivaldi-stable",
	} {
		if p, err := exec.LookPath(bin); err == nil {
			return p
		}
	}
	return ""
}

func hideWindow(_ *exec.Cmd) {}

func openDefaultBrowser(url string) error {
	return exec.Command("xdg-open", url).Start()
}
