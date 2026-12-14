//go:build darwin

package elevate

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// IsPrivileged reports whether the process is already running as root.
func IsPrivileged(_ string) bool { return os.Geteuid() == 0 }

// PromptlessHint returns an optional OS-specific tip (empty on macOS).
func PromptlessHint(_ string) string { return "" }

func hideWindow(_ *exec.Cmd) {}

func spawnElevated(ctx context.Context, workerExe, handoffPath string) error {
	shellCmd := fmt.Sprintf("%s _worker --handoff %s >/dev/null 2>&1 &",
		shQuote(workerExe), shQuote(handoffPath))
	script := fmt.Sprintf(
		`do shell script %s with administrator privileges with prompt "OpenTether needs administrator privileges to create its virtual network adapter."`,
		appleScriptQuote(shellCmd),
	)
	out, err := exec.CommandContext(ctx, "osascript", "-e", script).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(msg, "(-128)") || strings.Contains(strings.ToLower(msg), "user canceled") {
			return ErrCancelled
		}
		return fmt.Errorf("macOS elevation failed: %v (%s)", err, msg)
	}
	return nil
}

func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func appleScriptQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}
