// Package elevate starts the privileged OpenTether tunnel worker
// (`opentether _worker`) on demand while keeping the desktop UI unprivileged.
package elevate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// ErrCancelled is returned when the user dismisses the OS administrator prompt.
var ErrCancelled = errors.New("administrator prompt was cancelled")

// FindWorkerExecutable locates the `opentether` CLI/worker binary sitting next
// to the current executable, or in PATH.
func FindWorkerExecutable() (string, error) {
	name := "opentether"
	if runtime.GOOS == "windows" {
		name = "opentether.exe"
	}
	if self, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(self); err == nil {
			self = resolved
		}
		candidate := filepath.Join(filepath.Dir(self), name)
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			return candidate, nil
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("could not find %s next to the UI executable or in PATH", name)
}

// StartWorker launches `workerExe _worker --handoff handoffPath`, elevating
// via the OS prompt only if the current process / binary does not already have
// network adapter privileges.
func StartWorker(ctx context.Context, workerExe, handoffPath string) error {
	if IsPrivileged(workerExe) {
		cmd := exec.Command(workerExe, "_worker", "--handoff", handoffPath)
		cmd.Dir = filepath.Dir(workerExe)
		hideWindow(cmd)
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("start tunnel worker: %w", err)
		}
		go func() { _ = cmd.Wait() }()
		return nil
	}
	return spawnElevated(ctx, workerExe, handoffPath)
}
