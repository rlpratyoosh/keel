package pipeline

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"text/template"
	"time"

	"github.com/keel-cli/keel/internal/model"
	"github.com/keel-cli/keel/internal/prompts"
	"github.com/keel-cli/keel/internal/schema"
)

const (
	emDash = '\u2014'
	enDash = '\u2013'

	maxDiagBytes = 16 * 1024
)

var requiredTemplates = []string{
	"spec_audit.tmpl",
	"spec_fix.tmpl",
	"architecture.tmpl",
	"planning.tmpl",
	"rules.tmpl",
	"milestone_0.tmpl",
	"test_milestone.tmpl",
	"dev_milestone.tmpl",
	"level1_verify.tmpl",
	"level1_fix.tmpl",
}

var allowedFreshNonGitEntries = map[string]bool{
	"spec.md":    true,
	".gitignore": true,
	".keel.json": true,
	".workflow":  true,
}

var allowedFreshGitUntracked = map[string]bool{
	"spec.md":    true,
	".gitignore": true,
	".keel.json": true,
}

type InitOptions struct {
	ProjectDir string
	Level      int
	SpecIters  int
	Resume     bool
	AgyBin     string
	PromptsDir string
	Now        string
}

type InitResult struct {
	State    model.WorkflowState
	lockFile *os.File
}

func (r *InitResult) Release() error {
	if r == nil || r.lockFile == nil {
		return nil
	}
	f := r.lockFile
	r.lockFile = nil
	flockErr := syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	closeErr := f.Close()
	if flockErr != nil {
		return flockErr
	}
	return closeErr
}

func RunPreflightAndInit(ctx context.Context, opts InitOptions) (*InitResult, error) {
	absDir, err := validateReadOnlyPreflight(ctx, opts)
	if err != nil {
		return nil, err
	}

	workflowDir := filepath.Join(absDir, ".workflow")
	lockPath := filepath.Join(workflowDir, "run.lock")
	var lockFile *os.File
	releaseLock := func() {
		if lockFile != nil {
			_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
			_ = lockFile.Close()
			lockFile = nil
		}
	}
	defer func() {
		releaseLock()
	}()

	workflowExists, err := dirExistsOrReject(workflowDir)
	if err != nil {
		return nil, err
	}
	if workflowExists {
		lockFile, err = acquireFlock(lockPath)
		if err != nil {
			return nil, err
		}
	}

	if opts.Resume {
		statePath := filepath.Join(workflowDir, "state.json")
		stateBytes, err := os.ReadFile(statePath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, model.NewExitError(2, "cannot resume: .workflow/state.json not found", err)
			}
			return nil, model.NewExitError(1, "failed to read .workflow/state.json", err)
		}
		var state model.WorkflowState
		if err := json.Unmarshal(stateBytes, &state); err == nil && state.MilestonesSHA256 != "" {
			data, readErr := os.ReadFile(filepath.Join(absDir, "milestones.json"))
			if readErr != nil {
				return nil, model.NewExitError(2, "cannot resume: milestones.json is missing or unreadable", readErr)
			}
			sum := sha256.Sum256(data)
			got := hex.EncodeToString(sum[:])
			if got != state.MilestonesSHA256 {
				return nil, model.NewExitError(2, fmt.Sprintf("milestones.json sha256 mismatch: got %s, want %s", got, state.MilestonesSHA256), nil)
			}
		}
		return nil, model.NewExitError(1, "resume is not implemented yet", nil)
	}

	statePath := filepath.Join(workflowDir, "state.json")
	if _, err := os.Stat(statePath); err == nil {
		return nil, model.NewExitError(2, ".workflow/state.json already exists; pass --resume or remove .workflow/", nil)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, model.NewExitError(1, "failed to stat .workflow/state.json", err)
	}

	gitExists, err := pathExists(filepath.Join(absDir, ".git"))
	if err != nil {
		return nil, model.NewExitError(1, "failed to inspect .git", err)
	}
	if !gitExists {
		if err := validateFreshNonGitDir(absDir); err != nil {
			return nil, err
		}
	} else {
		if err := validateFreshGitRepo(ctx, absDir); err != nil {
			return nil, err
		}
	}

	if !workflowExists {
		for _, sub := range []string{"reports", "logs", "schemas"} {
			if err := os.MkdirAll(filepath.Join(workflowDir, sub), 0o755); err != nil {
				return nil, model.NewExitError(1, "failed to create .workflow directories", err)
			}
		}
		lockFile, err = acquireFlock(lockPath)
		if err != nil {
			return nil, err
		}
	} else {
		for _, sub := range []string{"reports", "logs", "schemas"} {
			if err := os.MkdirAll(filepath.Join(workflowDir, sub), 0o755); err != nil {
				return nil, model.NewExitError(1, "failed to ensure .workflow directories", err)
			}
		}
	}

	state, err := runStage0Init(ctx, absDir, gitExists, opts)
	if err != nil {
		return nil, err
	}

	res := &InitResult{
		State:    state,
		lockFile: lockFile,
	}
	lockFile = nil
	return res, nil
}

func validateReadOnlyPreflight(ctx context.Context, opts InitOptions) (string, error) {
	info, err := os.Stat(opts.ProjectDir)
	if err != nil {
		return "", model.NewExitError(2, fmt.Sprintf("project directory %q is inaccessible", opts.ProjectDir), err)
	}
	if !info.IsDir() {
		return "", model.NewExitError(2, fmt.Sprintf("project path %q is not a directory", opts.ProjectDir), nil)
	}
	absDir, err := filepath.Abs(opts.ProjectDir)
	if err != nil {
		return "", model.NewExitError(1, "failed to resolve absolute project directory", err)
	}

	if _, err := exec.LookPath("git"); err != nil {
		return "", model.NewExitError(2, "git executable not found", err)
	}
	if opts.AgyBin == "" {
		return "", model.NewExitError(2, "agy executable path is empty", nil)
	}
	if _, err := exec.LookPath(opts.AgyBin); err != nil {
		return "", model.NewExitError(2, fmt.Sprintf("agy executable %q is not executable", opts.AgyBin), err)
	}

	if err := validateGitIdentity(ctx, absDir); err != nil {
		return "", err
	}

	if opts.PromptsDir != "" {
		if err := validatePromptsDir(opts.PromptsDir); err != nil {
			return "", err
		}
	}

	if !opts.Resume {
		if err := validateSeedSpec(filepath.Join(absDir, "spec.md")); err != nil {
			return "", err
		}
	}

	return absDir, nil
}

func validateGitIdentity(ctx context.Context, absDir string) error {
	gitExists, err := pathExists(filepath.Join(absDir, ".git"))
	if err != nil {
		return model.NewExitError(1, "failed to inspect .git", err)
	}

	var env []string
	if gitExists {
		env = gitRepoEnv(absDir, "")
	} else {
		env = gitCeilingEnv(filepath.Dir(absDir))
	}

	for _, key := range []string{"user.name", "user.email"} {
		out, exitCode, err := runGitRaw(ctx, absDir, env, "config", "--get", key)
		if err != nil {
			return model.NewExitError(1, fmt.Sprintf("failed to inspect git config %s", key), err)
		}
		if exitCode != 0 || strings.TrimSpace(string(out)) == "" {
			return model.NewExitError(2, fmt.Sprintf("git config %s is not set", key), nil)
		}
	}
	return nil
}

func validatePromptsDir(promptsDir string) error {
	info, err := os.Stat(promptsDir)
	if err != nil {
		return model.NewExitError(2, fmt.Sprintf("prompts directory %q is inaccessible", promptsDir), err)
	}
	if !info.IsDir() {
		return model.NewExitError(2, fmt.Sprintf("prompts path %q is not a directory", promptsDir), nil)
	}

	for _, name := range requiredTemplates {
		overridePath := filepath.Join(promptsDir, name)
		data, err := os.ReadFile(overridePath)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return model.NewExitError(2, fmt.Sprintf("failed to read prompt template %s", name), err)
			}
			data, err = prompts.EmbeddedTemplates.ReadFile("templates/" + name)
			if err != nil {
				return model.NewExitError(1, fmt.Sprintf("failed to read embedded template %s", name), err)
			}
		}
		if _, err := template.New(name).Parse(string(data)); err != nil {
			return model.NewExitError(2, fmt.Sprintf("invalid prompt template %s", name), err)
		}
	}
	return nil
}

func validateSeedSpec(specPath string) error {
	info, err := os.Stat(specPath)
	if err != nil {
		return model.NewExitError(2, "spec.md does not exist or is unreadable", err)
	}
	if !info.Mode().IsRegular() {
		return model.NewExitError(2, "spec.md must be a regular file", nil)
	}
	data, err := os.ReadFile(specPath)
	if err != nil {
		return model.NewExitError(2, "failed to read spec.md", err)
	}
	if len(data) == 0 {
		return model.NewExitError(2, "spec.md must not be empty", nil)
	}
	if line, r, found := findLongDashLine(string(data)); found {
		return model.NewExitError(2, fmt.Sprintf("spec.md contains forbidden dash U+%04X at line %d", r, line), nil)
	}
	return nil
}

func findLongDashLine(s string) (int, rune, bool) {
	line := 1
	for _, r := range s {
		if r == '\n' {
			line++
			continue
		}
		if r == emDash || r == enDash {
			return line, r, true
		}
	}
	return 0, 0, false
}

func validateFreshNonGitDir(absDir string) error {
	entries, err := os.ReadDir(absDir)
	if err != nil {
		return model.NewExitError(1, "failed to read project directory", err)
	}
	for _, entry := range entries {
		if !allowedFreshNonGitEntries[entry.Name()] {
			return model.NewExitError(2, fmt.Sprintf("disallowed pre-existing entry %q in non-git project directory", entry.Name()), nil)
		}
	}
	return nil
}

func validateFreshGitRepo(ctx context.Context, absDir string) error {
	env := gitRepoEnv(absDir, "")
	if _, code, err := runGitRaw(ctx, absDir, env, "symbolic-ref", "--quiet", "HEAD"); err != nil {
		return model.NewExitError(1, "failed to inspect HEAD symbolic ref", err)
	} else if code != 0 {
		return model.NewExitError(2, "repository HEAD is detached", nil)
	}

	out, code, err := runGitRaw(ctx, absDir, env, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return model.NewExitError(1, "failed to inspect git status", err)
	}
	if code != 0 {
		return model.NewExitError(2, fmt.Sprintf("git status failed: %s", strings.TrimSpace(string(out))), nil)
	}

	tokens := bytes.Split(out, []byte{0})
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if len(tok) == 0 {
			continue
		}
		if len(tok) < 4 || tok[2] != ' ' {
			return model.NewExitError(1, fmt.Sprintf("unexpected git status entry: %q", string(tok)), nil)
		}
		xy := string(tok[:2])
		path := string(tok[3:])
		if xy[0] == 'R' || xy[0] == 'C' || xy[1] == 'R' || xy[1] == 'C' {
			i++
		}
		if xy == "??" {
			if allowedFreshGitUntracked[path] || path == ".workflow" || strings.HasPrefix(path, ".workflow/") {
				continue
			}
			return model.NewExitError(2, fmt.Sprintf("disallowed untracked file %q in repository", path), nil)
		}
		if xy == "!!" {
			continue
		}
		return model.NewExitError(2, fmt.Sprintf("repository has uncommitted or staged change (%s %s)", xy, path), nil)
	}
	return nil
}

func runStage0Init(ctx context.Context, absDir string, gitExists bool, opts InitOptions) (model.WorkflowState, error) {
	schemasDir := filepath.Join(absDir, ".workflow", "schemas")
	if err := materializeEmbeddedSchemas(schemasDir); err != nil {
		return model.WorkflowState{}, model.NewExitError(1, "failed to materialize schemas", err)
	}

	if !gitExists {
		initEnv := filteredBaseEnv()
		out, code, err := runGitRaw(ctx, absDir, initEnv, "init")
		if err != nil {
			return model.WorkflowState{}, model.NewExitError(1, "failed to run git init", err)
		}
		if code != 0 {
			return model.WorkflowState{}, model.NewExitError(1, fmt.Sprintf("git init failed: %s", strings.TrimSpace(string(out))), nil)
		}
	}

	requiredIgnoreLines := []string{".workflow/", ".keel.json"}
	if err := ensureLinesPresent(filepath.Join(absDir, ".git", "info", "exclude"), requiredIgnoreLines); err != nil {
		return model.WorkflowState{}, model.NewExitError(1, "failed to update .git/info/exclude", err)
	}
	if err := ensureLinesPresent(filepath.Join(absDir, ".gitignore"), requiredIgnoreLines); err != nil {
		return model.WorkflowState{}, model.NewExitError(1, "failed to update .gitignore", err)
	}

	env := gitRepoEnv(absDir, opts.Now)
	if out, code, err := runGitRaw(ctx, absDir, env, "add", "--", "spec.md", ".gitignore"); err != nil {
		return model.WorkflowState{}, model.NewExitError(1, "failed to stage initial files", err)
	} else if code != 0 {
		return model.WorkflowState{}, model.NewExitError(1, fmt.Sprintf("git add failed: %s", strings.TrimSpace(string(out))), nil)
	}

	_, unbornCode, err := runGitRaw(ctx, absDir, env, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return model.WorkflowState{}, model.NewExitError(1, "failed to check HEAD state", err)
	}
	headUnborn := unbornCode != 0

	shouldCommit := headUnborn
	if !shouldCommit {
		_, diffCode, err := runGitRaw(ctx, absDir, env, "diff", "--cached", "--quiet")
		if err != nil {
			return model.WorkflowState{}, model.NewExitError(1, "failed to check staged diff", err)
		}
		shouldCommit = diffCode != 0
	}

	if shouldCommit {
		out, code, err := runGitRaw(ctx, absDir, env, "-c", "commit.gpgsign=false", "commit", "--no-gpg-sign", "-m", "chore(init): add initial spec")
		if err != nil {
			return model.WorkflowState{}, model.NewExitError(1, "failed to run initial git commit", err)
		}
		if code != 0 {
			return model.WorkflowState{}, model.NewExitError(1, fmt.Sprintf("initial git commit failed: %s", strings.TrimSpace(string(out))), nil)
		}
	}

	headRefOut, code, err := runGitRaw(ctx, absDir, env, "symbolic-ref", "--quiet", "HEAD")
	if err != nil || code != 0 {
		return model.WorkflowState{}, model.NewExitError(1, "failed to read HEAD symbolic ref after init", err)
	}
	headSHAOut, code, err := runGitRaw(ctx, absDir, env, "rev-parse", "HEAD")
	if err != nil || code != 0 {
		return model.WorkflowState{}, model.NewExitError(1, "failed to read HEAD commit SHA after init", err)
	}

	updatedAt := opts.Now
	if updatedAt == "" {
		updatedAt = time.Now().UTC().Format(time.RFC3339)
	}

	state := model.WorkflowState{
		SchemaVersion: 1,
		Status:        model.StatusRunning,
		ExitCode:      0,
		Level:         opts.Level,
		SpecIters:     opts.SpecIters,
		NextStage:     model.StageSpecLoop,
		NextSpecIter:  1,
		NextMilestone: 0,
		NextSubstep:   model.SubstepAudit,
		GitHeadRef:    strings.TrimSpace(string(headRefOut)),
		LastCommitSHA: strings.TrimSpace(string(headSHAOut)),
		TestsLocked:   false,
		UpdatedAt:     updatedAt,
	}

	stateBytes, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return model.WorkflowState{}, model.NewExitError(1, "failed to marshal state.json", err)
	}
	stateBytes = append(stateBytes, '\n')
	if err := atomicWriteFile(filepath.Join(absDir, ".workflow", "state.json"), stateBytes, 0o644); err != nil {
		return model.WorkflowState{}, model.NewExitError(1, "failed to persist state.json", err)
	}

	return state, nil
}

func materializeEmbeddedSchemas(schemasDir string) error {
	if err := os.MkdirAll(schemasDir, 0o755); err != nil {
		return err
	}
	entries, err := fs.ReadDir(schema.EmbeddedSchemas, "schemas")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := schema.EmbeddedSchemas.ReadFile("schemas/" + entry.Name())
		if err != nil {
			return err
		}
		if err := atomicWriteFile(filepath.Join(schemasDir, entry.Name()), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func ensureLinesPresent(path string, required []string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	existing, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	normalized := strings.ReplaceAll(string(existing), "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	var buf bytes.Buffer
	buf.Write(existing)
	modified := false
	for _, line := range required {
		if slices.Contains(lines, line) {
			continue
		}
		if buf.Len() > 0 && buf.Bytes()[buf.Len()-1] != '\n' {
			buf.WriteByte('\n')
		}
		buf.WriteString(line)
		buf.WriteByte('\n')
		lines = append(lines, line)
		modified = true
	}
	if !modified && err == nil {
		return nil
	}
	return atomicWriteFile(path, buf.Bytes(), 0o644)
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmpPath := path + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func acquireFlock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, model.NewExitError(2, fmt.Sprintf("failed to open lock file %s", path), err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, model.NewExitError(2, "another keel run holds .workflow/run.lock", err)
	}
	return f, nil
}

func dirExistsOrReject(path string) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, model.NewExitError(1, fmt.Sprintf("failed to stat %s", path), err)
	}
	if !info.IsDir() {
		return false, model.NewExitError(2, fmt.Sprintf("%s exists and is not a directory", path), nil)
	}
	return true, nil
}

func pathExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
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

func gitRepoEnv(absDir string, now string) []string {
	env := filteredBaseEnv()
	env = append(env,
		"GIT_DIR="+filepath.Join(absDir, ".git"),
		"GIT_WORK_TREE="+absDir,
	)
	if now != "" {
		env = append(env,
			"GIT_AUTHOR_DATE="+now,
			"GIT_COMMITTER_DATE="+now,
		)
	}
	return env
}

func gitCeilingEnv(parentDir string) []string {
	env := filteredBaseEnv()
	env = append(env, "GIT_CEILING_DIRECTORIES="+parentDir)
	return env
}

func runGitRaw(ctx context.Context, dir string, env []string, args ...string) ([]byte, int, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	}
	cmd.WaitDelay = 5 * time.Second

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err == nil {
		return stdout.Bytes(), 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if stdout.Len() > 0 {
			return stdout.Bytes(), exitErr.ExitCode(), nil
		}
		errBytes := stderr.Bytes()
		if len(errBytes) > maxDiagBytes {
			errBytes = errBytes[len(errBytes)-maxDiagBytes:]
		}
		return errBytes, exitErr.ExitCode(), nil
	}
	return nil, -1, err
}
