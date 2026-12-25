//go:build !windows

package sandbox

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func configureProcess(cmd *exec.Cmd, _ ResourceLimits) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func terminateProcessGroup(pid int, grace time.Duration) error {
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	if grace > 0 {
		time.Sleep(grace)
	}
	return syscall.Kill(-pid, syscall.SIGKILL)
}

// tryLock takes f's lock without waiting. The kernel frees it when the process
// that holds f ends, however it ends.
func tryLock(f *os.File) error {
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("lock %s: %w", f.Name(), err)
	}
	return nil
}

// withResourceLimits sets the limits in the shell that then runs command, so
// they bind it; a limit the shell cannot set is skipped. The process limit is
// set only in the jail: RLIMIT_NPROC counts every thread of the user, which in
// the jail's user namespace is the command's own, but on the host (filter-only)
// is the whole desktop, so 256 there makes every fork fail.
func withResourceLimits(command string, limits ResourceLimits, jailed bool) string {
	script := fmt.Sprintf("ulimit -Sv %d 2>/dev/null || true; ulimit -t %d 2>/dev/null || true; ulimit -n %d 2>/dev/null || true; ",
		toKilobytes(limits.AddressSpaceBytes), limits.CPUSeconds, limits.OpenFiles)
	if jailed {
		script += fmt.Sprintf("ulimit -u %d 2>/dev/null || true; ", limits.Processes)
	}
	return script + command
}
