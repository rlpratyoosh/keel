package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/rlpratyoosh/keel/internal/execx"
)

const (
	defaultGitTimeout = 2 * time.Minute
	killGracePeriod   = 5 * time.Second
	maxStderrBytes    = 16 * 1024
)

type Repo struct {
	projectDir string
	now        string
}

func NewRepo(projectDir string, now string) *Repo {
	return &Repo{projectDir: projectDir, now: now}
}

func (r *Repo) Init(ctx context.Context) error {
	absDir, err := filepath.Abs(r.projectDir)
	if err != nil {
		return err
	}
	res, err := execx.RunCommand(ctx, execx.CmdSpec{
		Dir:     absDir,
		Name:    "git",
		Args:    []string{"init"},
		Env:     filteredBaseEnv(),
		Timeout: gitTimeout(ctx),
	})
	if err != nil {
		return err
	}
	if res.TimedOut {
		return errors.New("git init timed out")
	}
	if res.ExitCode != 0 {
		return formatGitError("git init", res.ExitCode, res.StderrTail, res.StdoutTail)
	}
	return nil
}

func (r *Repo) SymbolicRefHead(ctx context.Context) (string, error) {
	res, err := r.runGit(ctx, false, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", formatGitError("git symbolic-ref --quiet HEAD", res.ExitCode, res.StderrTail, res.StdoutTail)
	}
	return strings.TrimSpace(string(res.StdoutTail)), nil
}

func (r *Repo) RevParseHead(ctx context.Context) (string, error) {
	res, err := r.runGit(ctx, false, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", formatGitError("git rev-parse HEAD", res.ExitCode, res.StderrTail, res.StdoutTail)
	}
	return strings.TrimSpace(string(res.StdoutTail)), nil
}

func (r *Repo) StatusPorcelain(ctx context.Context) ([]StatusEntry, error) {
	stdout, stderr, exitCode, err := r.runGitFullStdout(ctx, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	if exitCode != 0 {
		return nil, formatGitError("git status --porcelain=v1 -z --untracked-files=all", exitCode, stderr, stdout)
	}
	return parseStatusPorcelainZ(stdout)
}

func (r *Repo) DiffNames(ctx context.Context, rev string, paths []string) ([]string, error) {
	args := []string{"diff", "--name-only", "-z", rev}
	if len(paths) > 0 {
		args = append(args, "--")
		args = append(args, paths...)
	}
	stdout, stderr, exitCode, err := r.runGitFullStdout(ctx, args...)
	if err != nil {
		return nil, err
	}
	if exitCode != 0 {
		return nil, formatGitError("git diff --name-only", exitCode, stderr, stdout)
	}
	var names []string
	for _, tok := range bytes.Split(stdout, []byte{0}) {
		if len(tok) == 0 {
			continue
		}
		names = append(names, string(tok))
	}
	return names, nil
}

func (r *Repo) DiffPatch(ctx context.Context, fromRev, toRev string) ([]byte, error) {
	stdout, stderr, exitCode, err := r.runGitFullStdout(ctx, "diff", fromRev+".."+toRev)
	if err != nil {
		return nil, err
	}
	if exitCode != 0 {
		return nil, formatGitError("git diff", exitCode, stderr, stdout)
	}
	return stdout, nil
}

func (r *Repo) ResetIndex(ctx context.Context) error {
	res, err := r.runGit(ctx, false, "reset")
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return formatGitError("git reset", res.ExitCode, res.StderrTail, res.StdoutTail)
	}
	return nil
}

func (r *Repo) RestoreBranchAndResetHard(ctx context.Context, headRef, sha string) error {
	if headRef == "" {
		return errors.New("head ref must not be empty")
	}
	if sha == "" {
		return errors.New("commit sha must not be empty")
	}
	res, err := r.runGit(ctx, false, "symbolic-ref", "HEAD", headRef)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return formatGitError("git symbolic-ref HEAD "+headRef, res.ExitCode, res.StderrTail, res.StdoutTail)
	}
	res, err = r.runGit(ctx, false, "reset", "--hard", sha)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return formatGitError("git reset --hard "+sha, res.ExitCode, res.StderrTail, res.StdoutTail)
	}
	return nil
}

func (r *Repo) CleanUntracked(ctx context.Context, excludes []string) error {
	args := []string{"clean", "-fd"}
	for _, ex := range excludes {
		if ex == "" {
			continue
		}
		args = append(args, "-e", ex)
	}
	res, err := r.runGit(ctx, false, args...)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return formatGitError("git clean", res.ExitCode, res.StderrTail, res.StdoutTail)
	}
	return nil
}

func (r *Repo) StagePaths(ctx context.Context, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	args := make([]string, 0, len(paths)+2)
	args = append(args, "add", "--")
	args = append(args, paths...)
	res, err := r.runGit(ctx, false, args...)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return formatGitError("git add", res.ExitCode, res.StderrTail, res.StdoutTail)
	}
	return nil
}

func (r *Repo) Commit(ctx context.Context, message string) (string, error) {
	res, err := r.runGit(ctx, true, "-c", "commit.gpgsign=false", "commit", "--no-gpg-sign", "-m", message)
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", formatGitError("git commit", res.ExitCode, res.StderrTail, res.StdoutTail)
	}
	return r.RevParseHead(ctx)
}

func (r *Repo) runGit(ctx context.Context, includeDates bool, args ...string) (execx.CmdResult, error) {
	absDir, err := filepath.Abs(r.projectDir)
	if err != nil {
		return execx.CmdResult{}, err
	}
	res, err := execx.RunCommand(ctx, execx.CmdSpec{
		Dir:     absDir,
		Name:    "git",
		Args:    args,
		Env:     r.repoEnv(absDir, includeDates),
		Timeout: gitTimeout(ctx),
	})
	if err != nil {
		return res, err
	}
	if res.TimedOut {
		return res, fmt.Errorf("git %s timed out", args[0])
	}
	return res, nil
}

func (r *Repo) runGitFullStdout(ctx context.Context, args ...string) ([]byte, []byte, int, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, -1, err
	}
	absDir, err := filepath.Abs(r.projectDir)
	if err != nil {
		return nil, nil, -1, err
	}

	runCtx := ctx
	cancel := func() {}
	if timeout := gitTimeout(ctx); timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()

	var stdout bytes.Buffer
	stderr := &tailWriter{limit: maxStderrBytes}

	cmd := exec.Command("git", args...)
	cmd.Dir = absDir
	cmd.Env = r.repoEnv(absDir, false)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdout = &stdout
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		return nil, nil, -1, err
	}

	pgid := cmd.Process.Pid
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	var waitErr error
	select {
	case waitErr = <-waitCh:
	case <-runCtx.Done():
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
		timer := time.NewTimer(killGracePeriod)
		select {
		case waitErr = <-waitCh:
			timer.Stop()
		case <-timer.C:
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			waitErr = <-waitCh
		}
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return stdout.Bytes(), stderr.data, -1, fmt.Errorf("git %s timed out", args[0])
		}
		return stdout.Bytes(), stderr.data, -1, runCtx.Err()
	}

	if waitErr == nil {
		return stdout.Bytes(), stderr.data, 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		return stdout.Bytes(), stderr.data, exitErr.ExitCode(), nil
	}
	return stdout.Bytes(), stderr.data, -1, waitErr
}

func (r *Repo) repoEnv(absDir string, includeDates bool) []string {
	env := filteredBaseEnv()
	env = append(env,
		"GIT_DIR="+filepath.Join(absDir, ".git"),
		"GIT_WORK_TREE="+absDir,
	)
	if includeDates && r.now != "" {
		env = append(env,
			"GIT_AUTHOR_DATE="+r.now,
			"GIT_COMMITTER_DATE="+r.now,
		)
	}
	return env
}

func filteredBaseEnv() []string {
	src := os.Environ()
	out := make([]string, 0, len(src)+4)
	for _, entry := range src {
		if strings.HasPrefix(entry, "GIT_DIR=") ||
			strings.HasPrefix(entry, "GIT_WORK_TREE=") ||
			strings.HasPrefix(entry, "GIT_CEILING_DIRECTORIES=") ||
			strings.HasPrefix(entry, "GIT_INDEX_FILE=") {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func gitTimeout(ctx context.Context) time.Duration {
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return 0
	}
	return defaultGitTimeout
}

func formatGitError(op string, exitCode int, stderr, stdout []byte) error {
	detail := strings.TrimSpace(string(stderr))
	if detail == "" {
		detail = strings.TrimSpace(string(stdout))
	}
	if detail == "" {
		return fmt.Errorf("%s failed with exit code %d", op, exitCode)
	}
	return fmt.Errorf("%s failed with exit code %d: %s", op, exitCode, detail)
}

type tailWriter struct {
	limit int
	data  []byte
}

func (w *tailWriter) Write(p []byte) (int, error) {
	n := len(p)
	if w.limit <= 0 || n == 0 {
		return n, nil
	}
	if n >= w.limit {
		w.data = append(w.data[:0], p[n-w.limit:]...)
		return n, nil
	}
	overflow := len(w.data) + n - w.limit
	if overflow > 0 {
		copy(w.data, w.data[overflow:])
		w.data = w.data[:len(w.data)-overflow]
	}
	w.data = append(w.data, p...)
	return n, nil
}
