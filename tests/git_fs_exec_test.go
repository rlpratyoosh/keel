package tests

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rlpratyoosh/keel/internal/execx"
	"github.com/rlpratyoosh/keel/internal/fsx"
	"github.com/rlpratyoosh/keel/internal/gitx"
)

func TestGitFsExecAtomicWriteFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "state.json")

	first := []byte(`{"version":1}` + "\n")
	if err := fsx.AtomicWriteFile(target, first, 0o600); err != nil {
		t.Fatalf("AtomicWriteFile initial write failed: %v", err)
	}

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read target after initial write: %v", err)
	}
	if !bytes.Equal(got, first) {
		t.Fatalf("initial content = %q, want %q", got, first)
	}

	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat target after initial write: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("initial perm = %o, want 600", info.Mode().Perm())
	}

	assertNoTmpFiles(t, dir)

	second := []byte(`{"version":2,"status":"updated"}` + "\n")
	if err := fsx.AtomicWriteFile(target, second, 0o644); err != nil {
		t.Fatalf("AtomicWriteFile overwrite failed: %v", err)
	}

	got, err = os.ReadFile(target)
	if err != nil {
		t.Fatalf("read target after overwrite: %v", err)
	}
	if !bytes.Equal(got, second) {
		t.Fatalf("overwritten content = %q, want %q", got, second)
	}

	info, err = os.Stat(target)
	if err != nil {
		t.Fatalf("stat target after overwrite: %v", err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Errorf("overwrite perm = %o, want 644", info.Mode().Perm())
	}

	assertNoTmpFiles(t, dir)
}

func assertNoTmpFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir %s: %v", dir, err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp") {
			t.Errorf("leftover temp file found in %s: %s", dir, entry.Name())
		}
	}
}

func TestGitFsExecAcquireLock(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "run.lock")

	firstLock, err := fsx.AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("first AcquireLock failed: %v", err)
	}
	if firstLock == nil {
		t.Fatalf("first AcquireLock returned nil lock")
	}
	t.Cleanup(func() {
		_ = firstLock.Release()
	})

	errCh := make(chan error, 1)
	go func() {
		secondLock, lockErr := fsx.AcquireLock(lockPath)
		if lockErr == nil && secondLock != nil {
			_ = secondLock.Release()
		}
		errCh <- lockErr
	}()

	select {
	case secondErr := <-errCh:
		if secondErr == nil {
			t.Fatalf("second concurrent AcquireLock succeeded while lock was held")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("second AcquireLock blocked instead of failing immediately with LOCK_NB")
	}

	if err := firstLock.Release(); err != nil {
		t.Fatalf("Release failed: %v", err)
	}

	reacquired, err := fsx.AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock after Release failed: %v", err)
	}
	if err := reacquired.Release(); err != nil {
		t.Fatalf("reacquired Release failed: %v", err)
	}
}

func TestGitFsExecDirLockAndUnlock(t *testing.T) {
	root := t.TempDir()
	testsDir := filepath.Join(root, "tests")
	nestedDir := filepath.Join(testsDir, "nested", "deep")
	deepFile := filepath.Join(nestedDir, "sample_test.go")
	topFile := filepath.Join(testsDir, "top.txt")

	writeFile(t, deepFile, "package deep\n", 0o644)
	writeFile(t, topFile, "top\n", 0o644)

	t.Cleanup(func() {
		_ = os.Chmod(testsDir, 0o755)
		_ = os.Chmod(filepath.Join(testsDir, "nested"), 0o755)
		_ = os.Chmod(nestedDir, 0o755)
		_ = os.Chmod(deepFile, 0o644)
		_ = os.Chmod(topFile, 0o644)
	})

	locked, err := fsx.IsDirLocked(testsDir)
	if err != nil {
		t.Fatalf("IsDirLocked before lock failed: %v", err)
	}
	if locked {
		t.Fatalf("expected unlocked directory before LockDir")
	}

	if err := fsx.LockDir(testsDir); err != nil {
		t.Fatalf("LockDir failed: %v", err)
	}

	locked, err = fsx.IsDirLocked(testsDir)
	if err != nil {
		t.Fatalf("IsDirLocked after lock failed: %v", err)
	}
	if !locked {
		t.Fatalf("expected locked directory after LockDir")
	}

	for _, p := range []string{testsDir, filepath.Join(testsDir, "nested"), nestedDir, deepFile, topFile} {
		info, statErr := os.Stat(p)
		if statErr != nil {
			t.Fatalf("stat %s while locked: %v", p, statErr)
		}
		if info.Mode().Perm()&0o222 != 0 {
			t.Errorf("%s still has write bits set while locked: %o", p, info.Mode().Perm())
		}
	}

	if os.Geteuid() != 0 {
		if rmErr := os.Remove(deepFile); rmErr == nil {
			t.Errorf("expected Remove on locked nested file to fail")
		}
	}

	if err := fsx.UnlockDirTopDown(testsDir); err != nil {
		t.Fatalf("UnlockDirTopDown failed: %v", err)
	}

	locked, err = fsx.IsDirLocked(testsDir)
	if err != nil {
		t.Fatalf("IsDirLocked after unlock failed: %v", err)
	}
	if locked {
		t.Fatalf("expected unlocked directory after UnlockDirTopDown")
	}

	if err := os.Remove(deepFile); err != nil {
		t.Fatalf("expected Remove on unlocked nested file to succeed, got: %v", err)
	}
	if err := os.RemoveAll(testsDir); err != nil {
		t.Fatalf("expected RemoveAll on unlocked tests dir to succeed, got: %v", err)
	}
}

func TestGitFsExecRunCommandTailAndLog(t *testing.T) {
	dir := t.TempDir()
	stdoutData := makeMarkedPayload("STDOUT_HEAD", "STDOUT_TAIL", 80*1024)
	stderrData := makeMarkedPayload("STDERR_HEAD", "STDERR_TAIL", 40*1024)
	stdoutSrc := filepath.Join(dir, "stdout.txt")
	stderrSrc := filepath.Join(dir, "stderr.txt")
	logPath := filepath.Join(dir, "cmd.log")

	writeFile(t, stdoutSrc, stdoutData, 0o644)
	writeFile(t, stderrSrc, stderrData, 0o644)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	res, err := execx.RunCommand(ctx, execx.CmdSpec{
		Dir:     dir,
		Name:    "/bin/sh",
		Args:    []string{"-c", "cat stdout.txt; cat stderr.txt >&2"},
		Timeout: 5 * time.Second,
		LogPath: logPath,
	})
	if err != nil {
		t.Fatalf("RunCommand failed: %v", err)
	}
	if res.TimedOut {
		t.Fatalf("expected TimedOut=false")
	}
	if res.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0", res.ExitCode)
	}

	const maxTail = 16 * 1024
	if len(res.StdoutTail) != maxTail {
		t.Errorf("len(StdoutTail) = %d, want %d", len(res.StdoutTail), maxTail)
	}
	if !bytes.Contains(res.StdoutTail, []byte("STDOUT_TAIL")) {
		t.Errorf("StdoutTail missing end marker STDOUT_TAIL")
	}
	if bytes.Contains(res.StdoutTail, []byte("STDOUT_HEAD")) {
		t.Errorf("StdoutTail unexpectedly contains start marker STDOUT_HEAD")
	}

	if len(res.StderrTail) != maxTail {
		t.Errorf("len(StderrTail) = %d, want %d", len(res.StderrTail), maxTail)
	}
	if !bytes.Contains(res.StderrTail, []byte("STDERR_TAIL")) {
		t.Errorf("StderrTail missing end marker STDERR_TAIL")
	}
	if bytes.Contains(res.StderrTail, []byte("STDERR_HEAD")) {
		t.Errorf("StderrTail unexpectedly contains start marker STDERR_HEAD")
	}

	diskLog, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read disk log %s: %v", logPath, err)
	}
	if len(diskLog) != len(stdoutData)+len(stderrData) {
		t.Errorf("disk log size = %d, want %d", len(diskLog), len(stdoutData)+len(stderrData))
	}
	for _, marker := range []string{"STDOUT_HEAD", "STDOUT_TAIL", "STDERR_HEAD", "STDERR_TAIL"} {
		if !bytes.Contains(diskLog, []byte(marker)) {
			t.Errorf("disk log missing marker %s", marker)
		}
	}

	nonZeroRes, err := execx.RunCommand(ctx, execx.CmdSpec{
		Dir:     dir,
		Name:    "/bin/sh",
		Args:    []string{"-c", "exit 42"},
		Timeout: 5 * time.Second,
		LogPath: filepath.Join(dir, "exit42.log"),
	})
	if err != nil {
		t.Fatalf("RunCommand exit 42 returned error: %v", err)
	}
	if nonZeroRes.TimedOut || nonZeroRes.ExitCode != 42 {
		t.Errorf("nonZeroRes = (exit=%d, timedOut=%v), want (42, false)", nonZeroRes.ExitCode, nonZeroRes.TimedOut)
	}
}

func makeMarkedPayload(headMarker, tailMarker string, totalBytes int) string {
	head := headMarker + "\n"
	tail := "\n" + tailMarker + "\n"
	padLen := totalBytes - len(head) - len(tail)
	return head + strings.Repeat("x", padLen) + tail
}

func TestGitFsExecRunCommandKillsProcessGroup(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "grandchild.pid")
	logPath := filepath.Join(dir, "timeout.log")

	script := `sleep 30 &
echo "$!" > "` + pidFile + `"
wait`

	var grandchildPID int
	t.Cleanup(func() {
		if grandchildPID > 0 {
			_ = syscall.Kill(grandchildPID, syscall.SIGKILL)
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	res, err := execx.RunCommand(ctx, execx.CmdSpec{
		Dir:     dir,
		Name:    "/bin/sh",
		Args:    []string{"-c", script},
		Timeout: 800 * time.Millisecond,
		LogPath: logPath,
	})
	if err != nil {
		t.Fatalf("RunCommand timeout test failed: %v", err)
	}
	if !res.TimedOut {
		t.Fatalf("expected TimedOut=true, got false (exit=%d)", res.ExitCode)
	}

	rawPID, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("read grandchild pidfile: %v", err)
	}
	grandchildPID, err = strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil || grandchildPID <= 0 {
		t.Fatalf("invalid grandchild pid %q: %v", string(rawPID), err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if processTerminated(grandchildPID) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("grandchild process %d is still alive after process-group timeout kill", grandchildPID)
}

func processTerminated(pid int) bool {
	err := syscall.Kill(pid, 0)
	if errors.Is(err, syscall.ESRCH) {
		return true
	}
	statBytes, readErr := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if readErr != nil {
		return true
	}
	statStr := string(statBytes)
	closeParen := strings.LastIndex(statStr, ")")
	if closeParen == -1 || closeParen+2 >= len(statStr) {
		return false
	}
	return statStr[closeParen+2] == 'Z'
}

func TestGitFsExecRepoCommitAndStatus(t *testing.T) {
	isolateGitEnv(t, false)
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	repo := gitx.NewRepo(dir, testNowRFC3339)
	if err := repo.Init(ctx); err != nil {
		t.Fatalf("repo.Init failed: %v", err)
	}
	if !fileExists(filepath.Join(dir, ".git")) {
		t.Fatalf("expected .git directory after repo.Init")
	}

	runGit(t, dir, "config", "user.name", "Keel Test")
	runGit(t, dir, "config", "user.email", "keel-test@example.com")
	runGit(t, dir, "config", "commit.gpgsign", "true")
	runGit(t, dir, "config", "gpg.program", "/nonexistent/gpg-binary")

	headRef, err := repo.SymbolicRefHead(ctx)
	if err != nil {
		t.Fatalf("SymbolicRefHead on unborn branch failed: %v", err)
	}
	if !strings.HasPrefix(headRef, "refs/heads/") {
		t.Fatalf("SymbolicRefHead = %q, want refs/heads/* prefix", headRef)
	}

	writeFile(t, filepath.Join(dir, "a.txt"), "initial a\n", 0o644)
	writeFile(t, filepath.Join(dir, "old.txt"), "initial old\n", 0o644)
	if err := repo.StagePaths(ctx, []string{"a.txt", "old.txt"}); err != nil {
		t.Fatalf("StagePaths failed: %v", err)
	}

	sha, err := repo.Commit(ctx, "chore(init): seed files")
	if err != nil {
		t.Fatalf("Commit failed (should ignore gpgsign via --no-gpg-sign): %v", err)
	}
	gotHead, err := repo.RevParseHead(ctx)
	if err != nil {
		t.Fatalf("RevParseHead failed: %v", err)
	}
	if sha != gotHead {
		t.Fatalf("Commit SHA %q != RevParseHead %q", sha, gotHead)
	}

	wantTime, err := time.Parse(time.RFC3339, testNowRFC3339)
	if err != nil {
		t.Fatalf("parse testNowRFC3339: %v", err)
	}
	for _, fmtArg := range []string{"%aI", "%cI"} {
		raw := runGit(t, dir, "log", "-1", "--format="+fmtArg)
		gotTime, parseErr := time.Parse(time.RFC3339, raw)
		if parseErr != nil {
			t.Fatalf("parse commit date %s=%q: %v", fmtArg, raw, parseErr)
		}
		if !gotTime.Equal(wantTime) {
			t.Errorf("commit date %s = %s, want %s", fmtArg, gotTime.UTC(), wantTime.UTC())
		}
	}

	writeFile(t, filepath.Join(dir, "a.txt"), "modified a\n", 0o644)
	writeFile(t, filepath.Join(dir, "new file.txt"), "untracked with space\n", 0o644)
	runGit(t, dir, "mv", "old.txt", "renamed.txt")

	entries, err := repo.StatusPorcelain(ctx)
	if err != nil {
		t.Fatalf("StatusPorcelain failed: %v", err)
	}

	var sawModified, sawUntracked, sawRenamed bool
	for _, e := range entries {
		switch {
		case e.Path == "a.txt" && strings.Contains(e.XY, "M"):
			sawModified = true
		case e.Path == "new file.txt" && e.XY == "??":
			sawUntracked = true
		case e.Path == "renamed.txt" && e.OrigPath == "old.txt" && strings.HasPrefix(e.XY, "R"):
			sawRenamed = true
		}
	}
	if !sawModified {
		t.Errorf("missing modified entry for a.txt in %+v", entries)
	}
	if !sawUntracked {
		t.Errorf("missing untracked entry for 'new file.txt' in %+v", entries)
	}
	if !sawRenamed {
		t.Errorf("missing renamed entry old.txt -> renamed.txt in %+v", entries)
	}
}

func TestGitFsExecRestoreBranchAndResetHard(t *testing.T) {
	t.Run("from_switched_branch", func(t *testing.T) {
		isolateGitEnv(t, false)
		dir := t.TempDir()
		initTempGitRepo(t, dir)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		repo := gitx.NewRepo(dir, testNowRFC3339)
		writeFile(t, filepath.Join(dir, "tracked.txt"), "clean state\n", 0o644)
		runGit(t, dir, "add", "--", "tracked.txt")
		runGit(t, dir, "-c", "commit.gpgsign=false", "commit", "--no-gpg-sign", "-m", "chore: baseline")

		origRef := runGit(t, dir, "symbolic-ref", "--quiet", "HEAD")
		origSHA := runGit(t, dir, "rev-parse", "HEAD")

		runGit(t, dir, "checkout", "-b", "evil")
		writeFile(t, filepath.Join(dir, "tracked.txt"), "tampered on evil\n", 0o644)
		runGit(t, dir, "add", "--", "tracked.txt")
		runGit(t, dir, "-c", "commit.gpgsign=false", "commit", "--no-gpg-sign", "-m", "bad: evil commit")

		if err := repo.RestoreBranchAndResetHard(ctx, origRef, origSHA); err != nil {
			t.Fatalf("RestoreBranchAndResetHard from switched branch failed: %v", err)
		}

		if gotRef := runGit(t, dir, "symbolic-ref", "--quiet", "HEAD"); gotRef != origRef {
			t.Errorf("HEAD ref = %q, want %q", gotRef, origRef)
		}
		if gotSHA := runGit(t, dir, "rev-parse", "HEAD"); gotSHA != origSHA {
			t.Errorf("HEAD sha = %q, want %q", gotSHA, origSHA)
		}
		data, err := os.ReadFile(filepath.Join(dir, "tracked.txt"))
		if err != nil {
			t.Fatalf("read tracked.txt: %v", err)
		}
		if string(data) != "clean state\n" {
			t.Errorf("tracked.txt = %q, want %q", string(data), "clean state\n")
		}
	})

	t.Run("from_detached_head", func(t *testing.T) {
		isolateGitEnv(t, false)
		dir := t.TempDir()
		initTempGitRepo(t, dir)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		repo := gitx.NewRepo(dir, testNowRFC3339)
		writeFile(t, filepath.Join(dir, "tracked.txt"), "clean state\n", 0o644)
		runGit(t, dir, "add", "--", "tracked.txt")
		runGit(t, dir, "-c", "commit.gpgsign=false", "commit", "--no-gpg-sign", "-m", "chore: baseline")

		origRef := runGit(t, dir, "symbolic-ref", "--quiet", "HEAD")
		origSHA := runGit(t, dir, "rev-parse", "HEAD")

		runGit(t, dir, "checkout", "--detach", origSHA)
		writeFile(t, filepath.Join(dir, "tracked.txt"), "tampered detached\n", 0o644)
		runGit(t, dir, "add", "--", "tracked.txt")
		runGit(t, dir, "-c", "commit.gpgsign=false", "commit", "--no-gpg-sign", "-m", "bad: detached commit")

		if err := repo.RestoreBranchAndResetHard(ctx, origRef, origSHA); err != nil {
			t.Fatalf("RestoreBranchAndResetHard from detached HEAD failed: %v", err)
		}

		if gotRef := runGit(t, dir, "symbolic-ref", "--quiet", "HEAD"); gotRef != origRef {
			t.Errorf("HEAD ref = %q, want %q", gotRef, origRef)
		}
		if gotSHA := runGit(t, dir, "rev-parse", "HEAD"); gotSHA != origSHA {
			t.Errorf("HEAD sha = %q, want %q", gotSHA, origSHA)
		}
		data, err := os.ReadFile(filepath.Join(dir, "tracked.txt"))
		if err != nil {
			t.Fatalf("read tracked.txt: %v", err)
		}
		if string(data) != "clean state\n" {
			t.Errorf("tracked.txt = %q, want %q", string(data), "clean state\n")
		}
	})
}
