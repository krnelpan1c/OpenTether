//go:build linux

package elevate

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const capNetAdminBit = 12 // CAP_NET_ADMIN

// IsPrivileged reports whether the process is root, already holds
// CAP_NET_ADMIN, or workerExe carries CAP_NET_ADMIN file capabilities.
func IsPrivileged(workerExe string) bool {
	if os.Geteuid() == 0 {
		return true
	}
	if processHasCapNetAdmin() {
		return true
	}
	if workerExe != "" && fileHasCapNetAdmin(workerExe) {
		return true
	}
	return false
}

// PromptlessHint returns a one-liner Linux users can run once to grant
// CAP_NET_ADMIN to opentether so pkexec never prompts again.
func PromptlessHint(workerExe string) string {
	if workerExe == "" || IsPrivileged(workerExe) {
		return ""
	}
	return fmt.Sprintf("sudo setcap cap_net_admin+eip %q", workerExe)
}

func hideWindow(_ *exec.Cmd) {}

func spawnElevated(ctx context.Context, workerExe, handoffPath string) error {
	pkexec, err := exec.LookPath("pkexec")
	if err != nil {
		return fmt.Errorf("pkexec not found; install polkit or grant CAP_NET_ADMIN with: sudo setcap cap_net_admin+eip %q", workerExe)
	}
	cmd := exec.Command(pkexec, workerExe, "_worker", "--handoff", handoffPath)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start pkexec: %w", err)
	}
	// pkexec stays alive for the duration of the worker; watch briefly so
	// immediate auth cancellation (exit 126/127) surfaces promptly.
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	select {
	case err := <-exited:
		var ee *exec.ExitError
		if errors.As(err, &ee) && (ee.ExitCode() == 126 || ee.ExitCode() == 127) {
			return ErrCancelled
		}
		if err != nil {
			return fmt.Errorf("pkexec failed: %w", err)
		}
		return nil
	case <-time.After(300 * time.Millisecond):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func processHasCapNetAdmin() bool {
	f, err := os.Open("/proc/self/status")
	if err != nil {
		return false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if val, ok := strings.CutPrefix(line, "CapEff:"); ok {
			mask, err := strconv.ParseUint(strings.TrimSpace(val), 16, 64)
			return err == nil && (mask&(1<<capNetAdminBit)) != 0
		}
	}
	return false
}

// fileHasCapNetAdmin checks the Linux VFS v2/v3 security.capability xattr.
func fileHasCapNetAdmin(path string) bool {
	var buf [24]byte
	n, err := unix.Getxattr(path, "security.capability", buf[:])
	if err != nil || n < 20 {
		return false
	}
	magic := binary.LittleEndian.Uint32(buf[0:4])
	version := magic & 0xFF000000
	effective := (magic & 1) != 0
	if !effective || (version != 0x02000000 && version != 0x03000000) {
		return false
	}
	permittedLow := binary.LittleEndian.Uint32(buf[4:8])
	return (permittedLow & (1 << capNetAdminBit)) != 0
}
