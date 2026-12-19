package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agentd/internal/models"
)

const defaultInactivityLimit = 60 * time.Second
const defaultMaxLogBytes = 5 * 1024 * 1024
const defaultKillGrace = 2 * time.Second

type BashExecutor struct {
	Root        string
	Sink        models.EventSink
	Inactivity  time.Duration
	KillGrace   time.Duration
	MaxLogBytes int
	Scrubber    Scrubber
	Limits      ResourceLimits
	// AgentLimits bounds an ACP agent's process (AgentCommand): only
	// AddressSpaceBytes and CPUSeconds are used; zero takes the default.
	AgentLimits ResourceLimits
	// Backend selects the execution isolation: auto (default), bubblewrap
	// or filter-only. See internal/sandbox/bubblewrap.go.
	Backend string
	// ToolchainPaths are absolute host directories bound read-only into the
	// jail at the same path; each one's bin directory (or the directory
	// itself when it has none) goes first on the jail's PATH (B-081).
	ToolchainPaths []string
	// Egress, when set, gives the jail its allowlisted network path; nil
	// keeps the builtin profile with no network.
	Egress *Egress
}

var _ Executor = (*BashExecutor)(nil)

func (e *BashExecutor) Execute(ctx context.Context, payload Payload) (Result, error) {
	if strings.TrimSpace(payload.Command) == "" {
		return Result{}, errors.New("command is required")
	}
	workspace, err := JailPath(e.Root, payload.WorkspacePath)
	if err != nil {
		return Result{}, err
	}
	if containsSudo(payload.Command) {
		slog.Debug("sandbox: sudo command blocked", "workspace", workspace, "task_id", payload.TaskID)
		emitLine(ctx, e.Sink, payload, "SANDBOX_VIOLATION", e.scrub("sudo command blocked; command: "+truncateCommand(payload.Command)))
		return Result{ExitCode: -1, Stderr: e.scrub("sudo command blocked")}, fmt.Errorf("%w: sudo is not allowed", models.ErrSandboxViolation)
	}
	if err := validateCommandPolicy(payload, workspace); err != nil {
		command := truncateCommand(payload.Command)
		slog.Warn("sandbox: directory escape attempt blocked", "workspace", workspace, "task_id", payload.TaskID, "error", e.scrub(err.Error()), "command", e.scrub(command))
		emitLine(ctx, e.Sink, payload, "SANDBOX_VIOLATION", e.scrub(err.Error()+"; command: "+command))
		return Result{ExitCode: -1}, err
	}
	if err := refuseEscapingSymlinks(workspace); err != nil {
		command := truncateCommand(payload.Command)
		slog.Warn("sandbox: workspace symlink escape blocked", "workspace", workspace, "task_id", payload.TaskID, "error", e.scrub(err.Error()), "command", e.scrub(command))
		emitLine(ctx, e.Sink, payload, "SANDBOX_VIOLATION", e.scrub(err.Error()+"; command: "+command))
		return Result{ExitCode: -1}, err
	}
	return e.run(ctx, workspace, payload)
}

func validateCommandPolicy(payload Payload, workspace string) error {
	if err := validateCommandPaths(payload.Command, workspace); err != nil {
		return err
	}
	return validateHostFactEvidence(payload.Intent, payload.Command)
}

// maxViolationCommandRunes bounds how much of a refused command is logged and
// stored in the SANDBOX_VIOLATION event.
const maxViolationCommandRunes = 300

func truncateCommand(command string) string {
	runes := []rune(strings.TrimSpace(command))
	if len(runes) <= maxViolationCommandRunes {
		return string(runes)
	}
	return string(runes[:maxViolationCommandRunes]) + "..."
}

// startCommand builds the process: plain `bash -c` filter-only, or the
// bubblewrap invocation when the backend resolves to a jail. A jailed
// process gets no host environment of its own — --clearenv plus --setenv
// carry everything — so cmd.Env stays nil there. The returned backend names
// which of the two ran the command. An explicit bubblewrap with no usable jail
// returns an error and no process: the command is refused, not run unjailed.
func (e *BashExecutor) startCommand(execCtx context.Context, workspace string, payload Payload, shell string) (*exec.Cmd, string, error) {
	name, args := "bash", []string{"-c", shell}
	env := nonInheritedEnv(payload.EnvVars)
	backend := BackendFilterOnly
	path, jailed, err := e.useJail(workspace, payload)
	if err != nil {
		return nil, "", err
	}
	if jailed {
		argv := jailArgv(path, workspace, payload.ReadOnlyWorkspace, env, e.ToolchainPaths, e.Egress, shell)
		name, args = argv[0], argv[1:]
		env = nil
		backend = BackendBubblewrap
	}
	cmd := exec.CommandContext(execCtx, name, args...)
	cmd.Dir = workspace
	cmd.Env = env
	cmd.Stdin = strings.NewReader("")
	return cmd, backend, nil
}

func (e *BashExecutor) run(ctx context.Context, workspace string, payload Payload) (Result, error) {
	started := time.Now()
	execCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	shell := withResourceLimits(payload.Command, e.resourceLimits())
	cmd, backend, err := e.startCommand(execCtx, workspace, payload, shell)
	if err != nil {
		return Result{ExitCode: -1}, err
	}
	configureProcess(cmd, e.resourceLimits())
	stdout, stderr, err := commandPipes(cmd)
	if err != nil {
		return Result{}, err
	}
	timedOut := make(chan struct{})
	var timeoutOnce sync.Once
	var processID atomic.Int32
	markTimedOut := func() {
		timeoutOnce.Do(func() {
			close(timedOut)
			cancel()
			if pid := processID.Load(); pid > 0 {
				_ = terminateProcessGroup(int(pid), e.killGrace())
			}
		})
	}
	activity := e.activity(markTimedOut)
	stdout = activity.watch(stdout)
	stderr = activity.watch(stderr)
	stopWallTimeout := e.startWallTimeout(payload, markTimedOut)
	defer stopWallTimeout()
	output := newCommandOutput(e.maxLogBytes(), e.scrubber())
	output.start(execCtx, e.Sink, payload, stdout, stderr)
	if err := cmd.Start(); err != nil {
		slog.Error("sandbox: command start failed", "workspace", workspace, "task_id", payload.TaskID, "error", err)
		cancel()
		output.wg.Wait()
		return Result{}, fmt.Errorf("start command: %w", err)
	}
	processID.Store(int32(cmd.Process.Pid))
	output.wg.Wait()
	waitErr := waitCommand(cmd, timedOut, e.killGrace())
	if drainErr := output.drainError(); drainErr != nil {
		slog.Error("sandbox: drain output failed", "workspace", workspace, "task_id", payload.TaskID, "error", drainErr)
		return Result{Backend: backend}, fmt.Errorf("drain output: %w", drainErr)
	}
	result := output.result(cmd, started, hasTimedOut(timedOut))
	result.Backend = backend
	if result.TimedOut {
		slog.Warn("sandbox: command timed out", "workspace", workspace, "task_id", payload.TaskID, "timeout_seconds", e.Inactivity.Seconds())
	} else if result.ExitCode != 0 {
		slog.Debug("sandbox: command exited with non-zero code", "workspace", workspace, "task_id", payload.TaskID, "exit_code", result.ExitCode)
	}
	return result, finishError(waitErr, result.TimedOut)
}

func (e *BashExecutor) activity(markTimedOut func()) *activityTracker {
	limit := e.Inactivity
	if limit <= 0 {
		limit = defaultInactivityLimit
	}
	return newActivityTracker(limit, markTimedOut)
}

func (e *BashExecutor) startWallTimeout(payload Payload, markTimedOut func()) func() {
	limit := payload.WallTimeout
	if limit <= 0 && payload.TimeoutLimit > 0 {
		limit = time.Duration(payload.TimeoutLimit) * time.Second
	}
	if limit <= 0 {
		return func() {}
	}
	timer := time.AfterFunc(limit, markTimedOut)
	return func() { timer.Stop() }
}

func commandPipes(cmd *exec.Cmd) (io.Reader, io.Reader, error) {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, fmt.Errorf("stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, nil, fmt.Errorf("stderr pipe: %w", err)
	}
	return stdout, stderr, nil
}

func waitCommand(cmd *exec.Cmd, timedOut <-chan struct{}, grace time.Duration) error {
	err := cmd.Wait()
	if hasTimedOut(timedOut) && cmd.Process != nil {
		_ = terminateProcessGroup(cmd.Process.Pid, grace)
	}
	return err
}

func finishError(err error, timedOut bool) error {
	if timedOut {
		return fmt.Errorf("%w: no output within limit", models.ErrExecutionTimeout)
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return nil
		}
		return fmt.Errorf("wait command: %w", err)
	}
	return nil
}

func hasTimedOut(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

var sudoPattern = regexp.MustCompile(`(?:^|&&|\|\||[;|])\s*sudo\b`)

func containsSudo(command string) bool {
	return sudoPattern.MatchString(command)
}

func (e *BashExecutor) scrub(value string) string {
	scrubber := e.scrubber()
	if scrubber == nil {
		return value
	}
	return scrubber.Scrub(value)
}

func (e *BashExecutor) scrubber() Scrubber {
	if e.Scrubber == nil {
		return NewScrubber(nil)
	}
	return e.Scrubber
}

func (e *BashExecutor) maxLogBytes() int {
	if e.MaxLogBytes <= 0 {
		return defaultMaxLogBytes
	}
	return e.MaxLogBytes
}

func (e *BashExecutor) killGrace() time.Duration {
	if e.KillGrace <= 0 {
		return defaultKillGrace
	}
	return e.KillGrace
}

func (e *BashExecutor) resourceLimits() ResourceLimits {
	limits := e.Limits
	if limits.AddressSpaceBytes == 0 {
		limits.AddressSpaceBytes = 2 * 1024 * 1024 * 1024
	}
	if limits.CPUSeconds == 0 {
		limits.CPUSeconds = 600
	}
	if limits.OpenFiles == 0 {
		limits.OpenFiles = 1024
	}
	if limits.Processes == 0 {
		limits.Processes = 256
	}
	return limits
}

func nonInheritedEnv(env []string) []string {
	if env == nil {
		return []string{}
	}
	return env
}
