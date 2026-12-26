package execx

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

const killGracePeriod = 5 * time.Second

type CmdSpec struct {
	Dir        string
	Name       string
	Args       []string
	Env        []string
	Timeout    time.Duration
	LogPath    string
	StdoutPath string
}

type CmdResult struct {
	ExitCode   int
	TimedOut   bool
	StdoutTail []byte
	StderrTail []byte
}

func RunCommand(ctx context.Context, spec CmdSpec) (CmdResult, error) {
	if err := ctx.Err(); err != nil {
		return CmdResult{}, err
	}

	var (
		runCtx context.Context
		cancel context.CancelFunc
	)
	if spec.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, spec.Timeout)
	} else {
		runCtx, cancel = context.WithCancel(ctx)
	}
	defer cancel()

	var (
		logFile      *os.File
		sharedLog    *lockedLogFile
		stdoutFile   *os.File
		sharedStdout *lockedLogFile
	)
	if spec.LogPath != "" {
		if err := os.MkdirAll(filepath.Dir(spec.LogPath), 0o755); err != nil {
			return CmdResult{}, err
		}
		f, err := os.OpenFile(spec.LogPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return CmdResult{}, err
		}
		logFile = f
		sharedLog = &lockedLogFile{file: f}
	}
	if spec.StdoutPath != "" {
		if err := os.MkdirAll(filepath.Dir(spec.StdoutPath), 0o755); err != nil {
			if logFile != nil {
				_ = logFile.Close()
			}
			return CmdResult{}, err
		}
		f, err := os.OpenFile(spec.StdoutPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			if logFile != nil {
				_ = logFile.Close()
			}
			return CmdResult{}, err
		}
		stdoutFile = f
		sharedStdout = &lockedLogFile{file: f}
	}

	stdoutTail := newRingBuffer(maxTailBytes)
	stderrTail := newRingBuffer(maxTailBytes)

	cmd := exec.Command(spec.Name, spec.Args...)
	cmd.Dir = spec.Dir
	if len(spec.Env) > 0 {
		cmd.Env = spec.Env
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdout = &teeTailWriter{log: sharedLog, extra: sharedStdout, tail: stdoutTail}
	cmd.Stderr = &teeTailWriter{log: sharedLog, tail: stderrTail}

	if err := cmd.Start(); err != nil {
		if stdoutFile != nil {
			_ = stdoutFile.Close()
		}
		if logFile != nil {
			_ = logFile.Close()
		}
		return CmdResult{}, err
	}

	pgid := cmd.Process.Pid
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	var (
		waitErr  error
		timedOut bool
		ctxErr   error
	)

	select {
	case waitErr = <-waitCh:
	case <-runCtx.Done():
		ctxErr = runCtx.Err()
		timedOut = errors.Is(ctxErr, context.DeadlineExceeded)
		killProcessGroup(pgid, syscall.SIGTERM)

		timer := time.NewTimer(killGracePeriod)
		select {
		case waitErr = <-waitCh:
			timer.Stop()
		case <-timer.C:
			killProcessGroup(pgid, syscall.SIGKILL)
			waitErr = <-waitCh
		}
	}

	var closeErr error
	if stdoutFile != nil {
		closeErr = errors.Join(closeErr, stdoutFile.Close())
	}
	if logFile != nil {
		closeErr = errors.Join(closeErr, logFile.Close())
	}

	res := CmdResult{
		TimedOut:   timedOut,
		StdoutTail: stdoutTail.Bytes(),
		StderrTail: stderrTail.Bytes(),
	}

	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		} else if !timedOut && ctxErr == nil {
			return res, errors.Join(waitErr, closeErr)
		}
	}

	if timedOut {
		return res, closeErr
	}
	if ctxErr != nil {
		return res, errors.Join(ctxErr, closeErr)
	}
	return res, closeErr
}

func killProcessGroup(pgid int, sig syscall.Signal) {
	if pgid <= 0 {
		return
	}
	err := syscall.Kill(-pgid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return
	}
}
