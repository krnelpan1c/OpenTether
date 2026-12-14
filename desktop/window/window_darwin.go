//go:build darwin

package window

import "os/exec"

func findChromium() string {
	return firstExisting([]string{
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
		"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
		"/Applications/Vivaldi.app/Contents/MacOS/Vivaldi",
	})
}

func hideWindow(_ *exec.Cmd) {}

func openDefaultBrowser(url string) error {
	return exec.Command("open", url).Start()
}
