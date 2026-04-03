package gitutil

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const defaultTimeout = 5 * time.Minute

// AuditLogger appends a line-based log of every executed command and high-level milestones.
// Each line is a single JSON object to keep the format machine-parseable.
type AuditLogger struct {
	mu   sync.Mutex
	f    *os.File
	enc  *json.Encoder
	path string
}

func NewAuditLogger(path string, metadata map[string]any) (*AuditLogger, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}

	l := &AuditLogger{
		f:    f,
		enc:  json.NewEncoder(f),
		path: path,
	}

	// Initial entry: where the log lives + metadata for run context.
	initial := map[string]any{
		"event": "run_start",
		"path":  path,
		"meta":  metadata,
	}
	if err := l.enc.Encode(initial); err != nil {
		_ = f.Close()
		return nil, err
	}
	return l, nil
}

func (l *AuditLogger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.f.Close()
}

func (l *AuditLogger) appendJSON(obj any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	_ = l.enc.Encode(obj)
}

func (l *AuditLogger) Milestone(name string, details map[string]string) {
	if l == nil {
		return
	}
	obj := map[string]any{
		"event":     "milestone",
		"name":      name,
		"details":   details,
		"timestamp": time.Now().UTC().Format(time.RFC3339Nano),
	}
	l.appendJSON(obj)
}

type CommandResult struct {
	Command  string `json:"command"`
	Dir      string `json:"dir"`
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout,omitempty"`
	Stderr   string `json:"stderr,omitempty"`
}

func (l *AuditLogger) CommandResult(res CommandResult) {
	if l == nil {
		return
	}
	obj := map[string]any{
		"event":     "command",
		"timestamp": time.Now().UTC().Format(time.RFC3339Nano),
		"result":    res,
	}
	l.appendJSON(obj)
}

type Runner struct {
	Timeout time.Duration
	Audit   *AuditLogger
}

// NewRunner constructs a runner with the provided audit logger.
func NewRunner(timeout time.Duration, audit *AuditLogger) *Runner {
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	return &Runner{Timeout: timeout, Audit: audit}
}

func truncate(s string, max int) string {
	if max <= 0 {
		return s
	}
	if len(s) <= max {
		return s
	}
	return s[:max] + fmt.Sprintf("\n[truncated to %d bytes]", max)
}

// Run executes a command and logs it to patch-audit.log. All git commands should be routed through this helper.
func (r *Runner) Run(ctx context.Context, dir, name string, args ...string) (CommandResult, error) {
	return r.runInternal(ctx, dir, name, nil, args...)
}

// RunWithStdin is like Run, but provides stdin content to the command.
func (r *Runner) RunWithStdin(ctx context.Context, dir, name string, stdin []byte, args ...string) (CommandResult, error) {
	return r.runInternal(ctx, dir, name, bytes.NewReader(stdin), args...)
}

func (r *Runner) runInternal(ctx context.Context, dir, name string, stdin io.Reader, args ...string) (CommandResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if r.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.Timeout)
		defer cancel()
	}

	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if stdin != nil {
		cmd.Stdin = stdin
	}

	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	fullCmd := strings.TrimSpace(name + " " + strings.Join(args, " "))

	err := cmd.Run()

	exitCode := 0
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		exitCode = exitErr.ProcessState.ExitCode()
	} else if err != nil {
		// Non-exit errors (e.g. context deadline, exec failure).
		exitCode = -1
	}

	stdout := truncate(stdoutBuf.String(), 64*1024)
	stderr := truncate(stderrBuf.String(), 64*1024)

	res := CommandResult{
		Command:  fullCmd,
		Dir:      dir,
		ExitCode: exitCode,
		Stdout:   "",
		Stderr:   "",
	}
	if stdout != "" {
		res.Stdout = stdout
	}
	if stderr != "" {
		res.Stderr = stderr
	}

	r.Audit.CommandResult(res)

	// Wrap errors with actionable info.
	if err != nil {
		// Include exit code (if available), and captured stderr.
		msg := fmt.Sprintf("command failed (exit_code=%d): %s", exitCode, fullCmd)
		if dir != "" {
			msg += " [dir=" + dir + "]"
		}
		if strings.TrimSpace(stderr) != "" {
			msg += ": " + truncate(strings.TrimSpace(stderr), 8*1024)
		} else if errors.As(err, &exitErr) == false && ctx.Err() != nil {
			msg += ": " + ctx.Err().Error()
		}
		return res, errors.New(msg)
	}

	return res, nil
}

// RunBytes executes a command and returns full stdout/stderr bytes to the caller.
// For audit log purposes, stdout/stderr are still truncated.
func (r *Runner) RunBytes(ctx context.Context, dir, name string, args ...string) ([]byte, []byte, int, error) {
	stdout, stderr, exitCode, err := r.runInternalBytes(ctx, dir, name, nil, args...)
	return stdout, stderr, exitCode, err
}

func (r *Runner) RunBytesWithStdin(ctx context.Context, dir, name string, stdin []byte, args ...string) ([]byte, []byte, int, error) {
	return r.runInternalBytes(ctx, dir, name, bytes.NewReader(stdin), args...)
}

func (r *Runner) runInternalBytes(ctx context.Context, dir, name string, stdin io.Reader, args ...string) ([]byte, []byte, int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if r.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.Timeout)
		defer cancel()
	}

	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if stdin != nil {
		cmd.Stdin = stdin
	}

	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	fullCmd := strings.TrimSpace(name + " " + strings.Join(args, " "))

	err := cmd.Run()

	exitCode := 0
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		exitCode = exitErr.ProcessState.ExitCode()
	} else if err != nil {
		exitCode = -1
	}

	stdoutRaw := stdoutBuf.Bytes()
	stderrRaw := stderrBuf.Bytes()

	// Log a truncated version (audit logs do not need full stdout/stderr for large blobs).
	stdoutLog := truncate(string(stdoutRaw), 64*1024)
	stderrLog := truncate(string(stderrRaw), 64*1024)

	res := CommandResult{
		Command:  fullCmd,
		Dir:      dir,
		ExitCode: exitCode,
	}
	if len(stdoutLog) > 0 {
		res.Stdout = stdoutLog
	}
	if len(stderrLog) > 0 {
		res.Stderr = stderrLog
	}
	r.Audit.CommandResult(res)

	if err != nil {
		msg := fmt.Sprintf("command failed (exit_code=%d): %s", exitCode, fullCmd)
		if dir != "" {
			msg += " [dir=" + dir + "]"
		}
		if strings.TrimSpace(res.Stderr) != "" {
			msg += ": " + truncate(strings.TrimSpace(res.Stderr), 8*1024)
		} else if errors.As(err, &exitErr) == false && ctx.Err() != nil {
			msg += ": " + ctx.Err().Error()
		}
		return stdoutRaw, stderrRaw, exitCode, errors.New(msg)
	}

	return stdoutRaw, stderrRaw, exitCode, nil
}

// Convenience helper: runs `git -C <dir> ...` and returns stdout as string.
func (r *Runner) Git(ctx context.Context, dir string, args ...string) (string, error) {
	res, err := r.Run(ctx, dir, "git", args...)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(res.Stdout, "\n"), nil
}

// Convenience helper: runs `git -C <dir> ...` and returns trimmed stdout and stderr.
func (r *Runner) GitRaw(ctx context.Context, dir string, args ...string) (string, string, error) {
	res, err := r.Run(ctx, dir, "git", args...)
	if err != nil {
		return "", "", err
	}
	return strings.TrimRight(res.Stdout, "\n"), strings.TrimRight(res.Stderr, "\n"), nil
}

// ParseExitCode is best-effort for callers who need to interpret raw stderr.
func ParseExitCode(err error) int {
	if err == nil {
		return 0
	}
	// Not used currently; left for future expansion.
	return 0
}

// CopyFile is kept for future use; not currently used.
func CopyFile(dst string, src io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(f, src)
	return err
}

func mustAtoi(s string) int {
	i, _ := strconv.Atoi(s)
	return i
}
