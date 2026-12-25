package tests

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/rlpratyoosh/keel/internal/model"
)

const m8MockAgySource = `package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type mockAttempt struct {
	Writes        map[string]string ` + "`json:\"writes\"`" + `
	Deletes       []string          ` + "`json:\"deletes\"`" + `
	CheckExists   []string          ` + "`json:\"check_exists\"`" + `
	ReadFiles     []string          ` + "`json:\"read_files\"`" + `
	ReadyFile     string            ` + "`json:\"ready_file\"`" + `
	WaitFile      string            ` + "`json:\"wait_file\"`" + `
	SleepMs       int               ` + "`json:\"sleep_ms\"`" + `
	Stdout        string            ` + "`json:\"stdout\"`" + `
	Stderr        string            ` + "`json:\"stderr\"`" + `
	StderrBytes   int               ` + "`json:\"stderr_bytes\"`" + `
	ExitCode      int               ` + "`json:\"exit_code\"`" + `
}

type mockScenario struct {
	Steps   map[string][]mockAttempt ` + "`json:\"steps\"`" + `
	Default mockAttempt              ` + "`json:\"default\"`" + `
}

type stateCursor struct {
	SchemaVersion    int    ` + "`json:\"schema_version\"`" + `
	Status           string ` + "`json:\"status\"`" + `
	ExitCode         int    ` + "`json:\"exit_code\"`" + `
	Level            int    ` + "`json:\"level\"`" + `
	SpecIters        int    ` + "`json:\"spec_iters\"`" + `
	NextStage        string ` + "`json:\"next_stage\"`" + `
	NextSpecIter     int    ` + "`json:\"next_spec_iter\"`" + `
	NextMilestone    int    ` + "`json:\"next_milestone\"`" + `
	NextSubstep      string ` + "`json:\"next_substep\"`" + `
	GitHeadRef       string ` + "`json:\"git_head_ref\"`" + `
	LastCommitSHA    string ` + "`json:\"last_commit_sha\"`" + `
	TestsLockSHA     string ` + "`json:\"tests_lock_sha\"`" + `
	PrevMilestoneSHA string ` + "`json:\"prev_milestone_sha\"`" + `
	MilestonesSHA256 string ` + "`json:\"milestones_sha256\"`" + `
	TestsLocked      bool   ` + "`json:\"tests_locked\"`" + `
	UpdatedAt        string ` + "`json:\"updated_at\"`" + `
	LastError        string ` + "`json:\"last_error\"`" + `
}

type traceEntry struct {
	StepKey      string            ` + "`json:\"step_key\"`" + `
	Attempt      int               ` + "`json:\"attempt\"`" + `
	Cwd          string            ` + "`json:\"cwd\"`" + `
	Args         []string          ` + "`json:\"args\"`" + `
	State        stateCursor       ` + "`json:\"state\"`" + `
	Exists       map[string]bool   ` + "`json:\"exists\"`" + `
	FileContents map[string]string ` + "`json:\"file_contents\"`" + `
	TestsModes   map[string]uint32 ` + "`json:\"tests_modes\"`" + `
}

func emitSizedStderr(total int) {
	if total <= 0 {
		return
	}
	head := "M8_STDERR_HEAD_MARKER\n"
	tail := "\nM8_STDERR_TAIL_MARKER\n"
	if total <= len(head)+len(tail) {
		_, _ = os.Stderr.WriteString((head + tail)[:total])
		return
	}
	_, _ = os.Stderr.WriteString(head)
	remaining := total - len(head) - len(tail)
	chunk := strings.Repeat("x", 1023) + "\n"
	for remaining >= len(chunk) {
		_, _ = os.Stderr.WriteString(chunk)
		remaining -= len(chunk)
	}
	if remaining > 0 {
		_, _ = os.Stderr.WriteString(strings.Repeat("x", remaining))
	}
	_, _ = os.Stderr.WriteString(tail)
}

func main() {
	mockDir := os.Getenv("KEEL_M8_MOCK_DIR")
	if mockDir == "" {
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintf(os.Stderr, "mock-agy exe error: %v\n", err)
			os.Exit(2)
		}
		mockDir = filepath.Dir(exe)
	}
	scenarioRaw, err := os.ReadFile(filepath.Join(mockDir, "scenario.json"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "mock-agy read scenario: %v\n", err)
		os.Exit(2)
	}
	var scenario mockScenario
	if err := json.Unmarshal(scenarioRaw, &scenario); err != nil {
		fmt.Fprintf(os.Stderr, "mock-agy decode scenario: %v\n", err)
		os.Exit(2)
	}

	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "mock-agy getwd: %v\n", err)
		os.Exit(2)
	}

	stateRaw, err := os.ReadFile(filepath.Join(cwd, ".workflow", "state.json"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "mock-agy read state.json: %v\n", err)
		os.Exit(2)
	}
	var cur stateCursor
	if err := json.Unmarshal(stateRaw, &cur); err != nil {
		fmt.Fprintf(os.Stderr, "mock-agy decode state.json: %v\n", err)
		os.Exit(2)
	}

	stepKey := cur.NextStage
	switch cur.NextStage {
	case "spec_loop":
		stepKey = "spec_loop:" + cur.NextSubstep + ":" + strconv.Itoa(cur.NextSpecIter)
	case "test_milestones":
		stepKey = "test_milestones:" + strconv.Itoa(cur.NextMilestone)
	case "implementation_loop":
		stepKey = "implementation_loop:" + cur.NextSubstep + ":" + strconv.Itoa(cur.NextMilestone)
	}

	countsPath := filepath.Join(mockDir, "counts.json")
	counts := map[string]int{}
	if raw, err := os.ReadFile(countsPath); err == nil {
		_ = json.Unmarshal(raw, &counts)
	}
	counts[stepKey]++
	attemptNum := counts[stepKey]
	if encoded, err := json.Marshal(counts); err == nil {
		_ = os.WriteFile(countsPath, encoded, 0o644)
	}

	action := scenario.Default
	if list, ok := scenario.Steps[stepKey]; ok && len(list) > 0 {
		idx := attemptNum - 1
		if idx >= len(list) {
			idx = len(list) - 1
		}
		action = list[idx]
	}

	exists := map[string]bool{}
	for _, rel := range action.CheckExists {
		_, statErr := os.Stat(filepath.Join(cwd, rel))
		exists[rel] = statErr == nil
	}

	fileContents := map[string]string{}
	for _, rel := range action.ReadFiles {
		raw, readErr := os.ReadFile(filepath.Join(cwd, rel))
		if readErr == nil {
			fileContents[rel] = string(raw)
		}
	}

	testsModes := map[string]uint32{}
	testsRoot := filepath.Join(cwd, "tests")
	if _, statErr := os.Stat(testsRoot); statErr == nil {
		_ = filepath.WalkDir(testsRoot, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			info, statErr := os.Lstat(path)
			if statErr != nil {
				return nil
			}
			rel, relErr := filepath.Rel(cwd, path)
			if relErr != nil {
				return nil
			}
			testsModes[filepath.ToSlash(rel)] = uint32(info.Mode().Perm())
			return nil
		})
	}

	entry := traceEntry{
		StepKey:      stepKey,
		Attempt:      attemptNum,
		Cwd:          cwd,
		Args:         os.Args[1:],
		State:        cur,
		Exists:       exists,
		FileContents: fileContents,
		TestsModes:   testsModes,
	}
	traceLine, _ := json.Marshal(entry)
	tracePath := filepath.Join(mockDir, "trace.jsonl")
	tf, err := os.OpenFile(tracePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err == nil {
		_, _ = tf.Write(append(traceLine, '\n'))
		_ = tf.Close()
	}

	for rel, content := range action.Writes {
		target := filepath.Join(cwd, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "mock-agy mkdir %s: %v\n", target, err)
			os.Exit(2)
		}
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "mock-agy write %s: %v\n", target, err)
			os.Exit(2)
		}
	}

	for _, rel := range action.Deletes {
		_ = os.Remove(filepath.Join(cwd, rel))
	}

	if action.ReadyFile != "" {
		_ = os.MkdirAll(filepath.Dir(action.ReadyFile), 0o755)
		_ = os.WriteFile(action.ReadyFile, []byte("ready\n"), 0o644)
	}

	if action.WaitFile != "" {
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			if _, statErr := os.Stat(action.WaitFile); statErr == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	if action.SleepMs > 0 {
		time.Sleep(time.Duration(action.SleepMs) * time.Millisecond)
	}

	if action.Stdout != "" {
		_, _ = os.Stdout.WriteString(action.Stdout)
	}
	if action.StderrBytes > 0 {
		emitSizedStderr(action.StderrBytes)
	}
	if action.Stderr != "" {
		_, _ = os.Stderr.WriteString(action.Stderr)
	}
	os.Exit(action.ExitCode)
}
`

type m8MockAttempt struct {
	Writes      map[string]string `json:"writes,omitempty"`
	Deletes     []string          `json:"deletes,omitempty"`
	CheckExists []string          `json:"check_exists,omitempty"`
	ReadFiles   []string          `json:"read_files,omitempty"`
	ReadyFile   string            `json:"ready_file,omitempty"`
	WaitFile    string            `json:"wait_file,omitempty"`
	SleepMs     int               `json:"sleep_ms,omitempty"`
	Stdout      string            `json:"stdout,omitempty"`
	Stderr      string            `json:"stderr,omitempty"`
	StderrBytes int               `json:"stderr_bytes,omitempty"`
	ExitCode    int               `json:"exit_code"`
}

type m8MockScenario struct {
	Steps   map[string][]m8MockAttempt `json:"steps"`
	Default m8MockAttempt              `json:"default"`
}

type m8MockTrace struct {
	StepKey      string              `json:"step_key"`
	Attempt      int                 `json:"attempt"`
	Cwd          string              `json:"cwd"`
	Args         []string            `json:"args"`
	State        model.WorkflowState `json:"state"`
	Exists       map[string]bool     `json:"exists"`
	FileContents map[string]string   `json:"file_contents"`
	TestsModes   map[string]uint32   `json:"tests_modes"`
}

type m8MockEnv struct {
	Dir       string
	BinPath   string
	TracePath string
}

type m8SyncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *m8SyncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *m8SyncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

var (
	m8MockBinOnce sync.Once
	m8MockBinPath string
	m8MockBinErr  error

	m8KeelBinOnce sync.Once
	m8KeelBinPath string
	m8KeelBinErr  error
)

func getM8MockBinary(t *testing.T) string {
	t.Helper()
	m8MockBinOnce.Do(func() {
		dir, err := os.MkdirTemp("", "keel-m8-mock-bin-*")
		if err != nil {
			m8MockBinErr = err
			return
		}
		srcPath := filepath.Join(dir, "main.go")
		binPath := filepath.Join(dir, "mock-agy-bin")
		if err := os.WriteFile(srcPath, []byte(m8MockAgySource), 0o644); err != nil {
			m8MockBinErr = err
			return
		}
		cmd := exec.Command("go", "build", "-o", binPath, srcPath)
		if out, err := cmd.CombinedOutput(); err != nil {
			m8MockBinErr = fmt.Errorf("compile m8 mock-agy: %w\n%s", err, string(out))
			return
		}
		m8MockBinPath = binPath
	})
	if m8MockBinErr != nil {
		t.Fatalf("%v", m8MockBinErr)
	}
	return m8MockBinPath
}

func getM8KeelBinary(t *testing.T) string {
	t.Helper()
	m8KeelBinOnce.Do(func() {
		dir, err := os.MkdirTemp("", "keel-m8-bin-*")
		if err != nil {
			m8KeelBinErr = err
			return
		}
		repoRoot, err := filepath.Abs("..")
		if err != nil {
			m8KeelBinErr = err
			return
		}
		binPath := filepath.Join(dir, "keel")
		cmd := exec.Command("go", "build", "-o", binPath, "./cmd/keel")
		cmd.Dir = repoRoot
		if out, err := cmd.CombinedOutput(); err != nil {
			m8KeelBinErr = fmt.Errorf("build keel binary: %w\n%s", err, string(out))
			return
		}
		m8KeelBinPath = binPath
	})
	if m8KeelBinErr != nil {
		t.Fatalf("%v", m8KeelBinErr)
	}
	return m8KeelBinPath
}

func buildM8MockAgy(t *testing.T, steps map[string][]m8MockAttempt) m8MockEnv {
	t.Helper()
	cachedBin := getM8MockBinary(t)
	mockDir := t.TempDir()
	binPath := filepath.Join(mockDir, "mock-agy")
	scenarioPath := filepath.Join(mockDir, "scenario.json")
	tracePath := filepath.Join(mockDir, "trace.jsonl")

	scenario := m8MockScenario{
		Steps: steps,
		Default: m8MockAttempt{
			Stderr:   "not logged in\n",
			ExitCode: 1,
		},
	}
	raw, err := json.Marshal(scenario)
	if err != nil {
		t.Fatalf("marshal m8 mock scenario: %v", err)
	}
	writeFile(t, scenarioPath, string(raw), 0o644)

	wrapper := "#!/bin/sh\nKEEL_M8_MOCK_DIR=" + m6ShellQuote(mockDir) + " exec " + m6ShellQuote(cachedBin) + " \"$@\"\n"
	writeFile(t, binPath, wrapper, 0o755)
	return m8MockEnv{
		Dir:       mockDir,
		BinPath:   binPath,
		TracePath: tracePath,
	}
}

func m8FilteredEnv(extraEnv map[string]string) []string {
	blockedPrefixes := []string{
		"KEEL_",
		"GIT_CONFIG_GLOBAL=",
		"GIT_CONFIG_SYSTEM=",
		"GIT_CONFIG_NOSYSTEM=",
		"GIT_AUTHOR_NAME=",
		"GIT_AUTHOR_EMAIL=",
		"GIT_COMMITTER_NAME=",
		"GIT_COMMITTER_EMAIL=",
		"GIT_DIR=",
		"GIT_WORK_TREE=",
	}
	var env []string
	for _, kv := range os.Environ() {
		skip := false
		for _, prefix := range blockedPrefixes {
			if strings.HasPrefix(kv, prefix) {
				skip = true
				break
			}
		}
		if !skip {
			env = append(env, kv)
		}
	}
	env = append(env,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Test Author",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test Committer",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	for k, v := range extraEnv {
		env = append(env, k+"="+v)
	}
	return env
}

func startM8KeelBin(t *testing.T, extraEnv map[string]string, args ...string) (*exec.Cmd, *m8SyncBuffer, *m8SyncBuffer) {
	t.Helper()
	bin := getM8KeelBinary(t)
	cmd := exec.Command(bin, args...)
	cmd.Env = m8FilteredEnv(extraEnv)
	stdout := &m8SyncBuffer{}
	stderr := &m8SyncBuffer{}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start keel %v: %v", args, err)
	}
	return cmd, stdout, stderr
}

func runM8KeelBin(t *testing.T, extraEnv map[string]string, args ...string) (int, string, string) {
	t.Helper()
	cmd, stdout, stderr := startM8KeelBin(t, extraEnv, args...)
	err := cmd.Wait()
	code := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else {
			t.Fatalf("wait keel %v: %v", args, err)
		}
	}
	return code, stdout.String(), stderr.String()
}

func waitM8File(t *testing.T, path string, done <-chan error, stderr *m8SyncBuffer, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		select {
		case err := <-done:
			t.Fatalf("keel exited before creating marker file %s: err=%v; stderr=%s", path, err, stderr.String())
		default:
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for marker file %s after %s; stderr=%s", path, timeout, stderr.String())
}

func startM8KeelDone(cmd *exec.Cmd) <-chan error {
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()
	return done
}

func readM8Traces(t *testing.T, tracePath string) []m8MockTrace {
	t.Helper()
	f, err := os.Open(tracePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("open trace %s: %v", tracePath, err)
	}
	defer f.Close()

	var traces []m8MockTrace
	sc := bufio.NewScanner(f)
	buf := make([]byte, 0, 64*1024)
	sc.Buffer(buf, 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var entry m8MockTrace
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("decode trace line %q: %v", line, err)
		}
		traces = append(traces, entry)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan trace %s: %v", tracePath, err)
	}
	return traces
}

func countM8Step(traces []m8MockTrace, stepKey string) int {
	n := 0
	for _, tr := range traces {
		if tr.StepKey == stepKey {
			n++
		}
	}
	return n
}

func findM8Trace(traces []m8MockTrace, stepKey string, attempt int) (m8MockTrace, bool) {
	for _, tr := range traces {
		if tr.StepKey == stepKey && tr.Attempt == attempt {
			return tr, true
		}
	}
	return m8MockTrace{}, false
}

func m8StepKeys(traces []m8MockTrace) []string {
	keys := make([]string, 0, len(traces))
	for _, tr := range traces {
		keys = append(keys, tr.StepKey)
	}
	return keys
}

func m8ExpectedSchemaForStep(stepKey string) string {
	switch {
	case strings.HasPrefix(stepKey, "spec_loop:audit:"), strings.HasPrefix(stepKey, "spec_loop:final_audit:"):
		return "audit_report.schema.json"
	case stepKey == "rules":
		return "rules_doc.schema.json"
	case stepKey == "milestone_0", strings.HasPrefix(stepKey, "test_milestones:"),
		strings.HasPrefix(stepKey, "implementation_loop:dev:"), strings.HasPrefix(stepKey, "implementation_loop:fix:"):
		return "milestone_report.schema.json"
	case strings.HasPrefix(stepKey, "implementation_loop:verify:"):
		return "audit_report.schema.json"
	default:
		return ""
	}
}

func assertM8AgyContractFlags(t *testing.T, tr m8MockTrace) {
	t.Helper()
	assertNoForbiddenAgyFlags(t, tr.Args)
	for _, flag := range []string{"--disable-slash-commands", "--no-server"} {
		if !slices.Contains(tr.Args, flag) {
			t.Errorf("%s attempt %d missing %s: %v", tr.StepKey, tr.Attempt, flag, tr.Args)
		}
	}
	if _, ok := findArgValue(tr.Args, "--print-timeout"); !ok {
		t.Errorf("%s attempt %d missing --print-timeout: %v", tr.StepKey, tr.Attempt, tr.Args)
	}
	logFile, ok := findArgValue(tr.Args, "--log-file")
	if !ok || !strings.Contains(filepath.ToSlash(logFile), ".workflow/logs/") {
		t.Errorf("%s attempt %d --log-file = %q, want path under .workflow/logs/", tr.StepKey, tr.Attempt, logFile)
	}
	if wantSchema := m8ExpectedSchemaForStep(tr.StepKey); wantSchema != "" {
		schemaPath, ok := findArgValue(tr.Args, "--json-schema")
		wantSuffix := filepath.Join(".workflow", "schemas", wantSchema)
		if !ok || !strings.HasSuffix(schemaPath, wantSuffix) {
			t.Errorf("%s attempt %d --json-schema = %q, want suffix %s", tr.StepKey, tr.Attempt, schemaPath, wantSuffix)
		}
	}
}

func assertM8TestsLockedInTrace(t *testing.T, tr m8MockTrace, wantPaths ...string) {
	t.Helper()
	for _, rel := range wantPaths {
		mode, ok := tr.TestsModes[rel]
		if !ok {
			t.Errorf("%s attempt %d missing mode snapshot for %s: %v", tr.StepKey, tr.Attempt, rel, tr.TestsModes)
			continue
		}
		if mode&0o222 != 0 {
			t.Errorf("%s attempt %d: %s mode = %04o, want write bits stripped", tr.StepKey, tr.Attempt, rel, mode)
		}
	}
}

func assertM8TestsUnlockedOnDisk(t *testing.T, dir string, wantPaths ...string) {
	t.Helper()
	for _, rel := range wantPaths {
		info, err := os.Stat(filepath.Join(dir, rel))
		if err != nil {
			t.Fatalf("stat %s: %v", rel, err)
		}
		if info.Mode().Perm()&0o200 == 0 {
			t.Errorf("%s mode = %04o, want owner write bit restored", rel, info.Mode().Perm())
		}
	}
}

func assertM8TestsLockedOnDisk(t *testing.T, dir string, wantPaths ...string) {
	t.Helper()
	for _, rel := range wantPaths {
		info, err := os.Stat(filepath.Join(dir, rel))
		if err != nil {
			t.Fatalf("stat %s: %v", rel, err)
		}
		if info.Mode().Perm()&0o222 != 0 {
			t.Errorf("%s mode = %04o, want write bits stripped", rel, info.Mode().Perm())
		}
	}
}

func m8DefaultScripts(t *testing.T, helperDir string, dropRunnerCache bool) model.MilestonesManifest {
	t.Helper()
	buildScript := m6WriteScript(t, helperDir, "build.sh", "test -f src/stub.go\n")
	lintScript := m6WriteScript(t, helperDir, "lint.sh", "exit 0\n")
	m1Cache := ""
	m2Cache := ""
	if dropRunnerCache {
		m1Cache = "echo cache > tests/.runner_cache_m1\n"
		m2Cache = "echo cache > tests/sub/.runner_cache_m2\n"
	}
	m1TestScript := m6WriteScript(t, helperDir, "m1_test.sh", m1Cache+"test -f src/m1.go\n")
	m2TestScript := m6WriteScript(t, helperDir, "m2_test.sh", m2Cache+"test -f src/m2.go\n")
	fullTestScript := m6WriteScript(t, helperDir, "full_test.sh", "test -f src/m1.go && test -f src/m2.go\n")
	return m7TwoMilestoneManifest(
		m6ShellQuote(buildScript),
		m6ShellQuote(lintScript),
		m6ShellQuote(m1TestScript),
		m6ShellQuote(m2TestScript),
		m6ShellQuote(fullTestScript),
	)
}

func m8BaseSteps(t *testing.T, manifest model.MilestonesManifest) map[string][]m8MockAttempt {
	t.Helper()
	return map[string][]m8MockAttempt{
		"spec_loop:audit:1": {{Stdout: auditPassJSON}},
		"architecture":      {{Writes: map[string]string{"architecture.md": validArchMD}}},
		"planning": {{Writes: map[string]string{
			"plan.md":         validPlanMD,
			"tests-plan.md":   validTestsPlanMD,
			"milestones.json": m7MilestonesJSON(t, manifest),
		}}},
		"rules": {{Stdout: validRulesDocJSON}},
		"milestone_0": {{
			Writes: map[string]string{
				".gitignore":  ".workflow/\n.keel.json\nbuild.out\n",
				"src/stub.go": "package src\n",
			},
			Stdout: m7ReportJSON(
				t,
				"Initialized project layout, ignores, and compilable stubs.",
				"src/stub.go",
				"Initial package stub",
				"Ignore build.out so generated artifacts stay untracked.",
			),
		}},
		"test_milestones:1": {{
			Writes: map[string]string{
				"tests/m1_test.txt": "test m1 assertions\n",
			},
			Stdout: m7ReportJSON(
				t,
				"Added upfront tests for core parser.",
				"tests/m1_test.txt",
				"Core parser contract tests",
				"Verify parser fails red before implementation.",
			),
		}},
		"test_milestones:2": {{
			Writes: map[string]string{
				"tests/sub/m2_test.txt": "test m2 assertions\n",
			},
			Stdout: m7ReportJSON(
				t,
				"Added upfront tests for CLI wiring.",
				"tests/sub/m2_test.txt",
				"CLI wiring contract tests",
				"Verify CLI wiring fails red before implementation.",
			),
		}},
		"implementation_loop:dev:1": {{
			Writes: map[string]string{"src/m1.go": "package src\n\nfunc Parse() string { return \"ok\" }\n"},
			Stdout: m7ReportJSON(t, "Implemented core parser logic.", "src/m1.go", "Core parser implementation", "Returns deterministic token."),
		}},
		"implementation_loop:dev:2": {{
			Writes: map[string]string{"src/m2.go": "package src\n\nfunc RunCLI() string { return Parse() }\n"},
			Stdout: m7ReportJSON(t, "Wired CLI entrypoint to parser.", "src/m2.go", "CLI wiring module", "Delegates parsing to m1."),
		}},
	}
}

func m8AssertRulesHeader(t *testing.T, dir string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "RULES.md"))
	if err != nil {
		t.Fatalf("read RULES.md: %v", err)
	}
	content := string(raw)
	if !strings.HasPrefix(content, canonicalRulesHeader) {
		t.Errorf("RULES.md does not start with canonical header.\ngot:\n%s\nwant prefix:\n%s", content, canonicalRulesHeader)
	}
	if !strings.Contains(content, "## Project-Specific Rules") {
		t.Errorf("RULES.md missing ## Project-Specific Rules:\n%s", content)
	}
}

func m8CountOccurrences(t *testing.T, path, substr string) int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return strings.Count(string(raw), substr)
}

func m8AssertNoLongDashesAndLength(t *testing.T, subjects []string) {
	t.Helper()
	for _, s := range subjects {
		if len(s) > 72 {
			t.Errorf("commit subject len = %d (> 72): %q", len(s), s)
		}
		if strings.ContainsRune(s, '\u2014') || strings.ContainsRune(s, '\u2013') {
			t.Errorf("commit subject contains long dash: %q", s)
		}
	}
}

func m8GenerateSizedFile(t *testing.T, path string, total int) {
	t.Helper()
	head := "M8_STDERR_HEAD_MARKER\n"
	tail := "\nM8_STDERR_TAIL_MARKER\n"
	var b strings.Builder
	b.Grow(total)
	b.WriteString(head)
	remaining := total - len(head) - len(tail)
	chunk := strings.Repeat("x", 1023) + "\n"
	for remaining >= len(chunk) {
		b.WriteString(chunk)
		remaining -= len(chunk)
	}
	if remaining > 0 {
		b.WriteString(strings.Repeat("x", remaining))
	}
	b.WriteString(tail)
	writeFile(t, path, b.String(), 0o644)
}

func TestResumeSignalsE2ESigtermMidM2AndResume(t *testing.T) {
	isolateGitEnv(t, true)
	dir := newSeedSpecProject(t)
	helperDir := t.TempDir()
	keelJSONContent := "{\n  \"level\": 0,\n  \"max_retries\": 1\n}\n"
	writeFile(t, filepath.Join(dir, ".keel.json"), keelJSONContent, 0o644)

	readyFile := filepath.Join(helperDir, "dev2.ready")
	manifest := m8DefaultScripts(t, helperDir, false)
	steps := m8BaseSteps(t, manifest)
	steps["implementation_loop:verify:1"] = []m8MockAttempt{{Stdout: auditOneBlockerJSON}}
	steps["implementation_loop:fix:1"] = []m8MockAttempt{{
		Writes: map[string]string{"src/m1.go": "package src\n\nfunc Parse() string { return \"fixed\" }\n"},
		Stdout: m7ReportJSON(t, "Resolved m1 verification finding.", "src/m1.go", "Core parser timeout fix", "Enforced explicit timeout rule."),
	}}
	steps["implementation_loop:dev:2"] = []m8MockAttempt{
		{
			Writes:    map[string]string{"src/partial_m2.go": "package src\n// incomplete before sigterm\n"},
			ReadyFile: readyFile,
			SleepMs:   30000,
		},
		{
			CheckExists: []string{"src/partial_m2.go", ".keel.json"},
			Writes:      map[string]string{"src/m2.go": "package src\n\nfunc RunCLI() string { return Parse() }\n"},
			Stdout:      m7ReportJSON(t, "Wired CLI entrypoint to parser.", "src/m2.go", "CLI wiring module", "Delegates parsing to m1."),
		},
	}
	steps["implementation_loop:verify:2"] = []m8MockAttempt{{Stdout: auditPassJSON}}

	mock := buildM8MockAgy(t, steps)
	cmd, _, stderr := startM8KeelBin(t, nil,
		"run",
		"--level", "1",
		"--agy-bin", mock.BinPath,
		"--now", testNowRFC3339,
		dir,
	)

	done := startM8KeelDone(cmd)
	waitM8File(t, readyFile, done, stderr, 20*time.Second)
	assertM8TestsLockedOnDisk(t, dir, "tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt")

	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM: %v", err)
	}
	waitErr := <-done
	exitCode := cmd.ProcessState.ExitCode()
	if waitErr != nil {
		if exitErr, ok := waitErr.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			t.Fatalf("wait after SIGTERM: %v", waitErr)
		}
	}
	if exitCode != 143 {
		t.Fatalf("SIGTERM exit code = %d, want 143; stderr=%s", exitCode, stderr.String())
	}

	assertM8TestsUnlockedOnDisk(t, dir, "tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt")

	gotKeelJSON, err := os.ReadFile(filepath.Join(dir, ".keel.json"))
	if err != nil {
		t.Fatalf(".keel.json missing after SIGTERM: %v", err)
	}
	if string(gotKeelJSON) != keelJSONContent {
		t.Errorf(".keel.json changed after SIGTERM: got %q, want %q", string(gotKeelJSON), keelJSONContent)
	}

	stateAfterSig := readWorkflowState(t, dir)
	if stateAfterSig.Status != model.StatusInterrupted {
		t.Errorf("status after SIGTERM = %q, want interrupted", stateAfterSig.Status)
	}
	if stateAfterSig.ExitCode != 143 {
		t.Errorf("exit_code after SIGTERM = %d, want 143", stateAfterSig.ExitCode)
	}
	if stateAfterSig.TestsLocked {
		t.Errorf("tests_locked after SIGTERM = true, want false")
	}
	if stateAfterSig.Level != 1 {
		t.Errorf("level after SIGTERM = %d, want 1", stateAfterSig.Level)
	}
	if stateAfterSig.NextStage != model.StageImplementationLoop || stateAfterSig.NextMilestone != 2 || stateAfterSig.NextSubstep != model.SubstepDev {
		t.Errorf("cursor after SIGTERM = (%s, %d, %s), want (implementation_loop, 2, dev)",
			stateAfterSig.NextStage, stateAfterSig.NextMilestone, stateAfterSig.NextSubstep)
	}

	resumeCode, _, resumeStderr := runM8KeelBin(t, nil,
		"run",
		"--resume",
		"--agy-bin", mock.BinPath,
		"--now", testNowRFC3339,
		dir,
	)
	if resumeCode != 0 {
		t.Fatalf("resume exit code = %d, want 0; stderr=%s", resumeCode, resumeStderr)
	}

	traces := readM8Traces(t, mock.TracePath)
	dev2Attempt2, ok := findM8Trace(traces, "implementation_loop:dev:2", 2)
	if !ok {
		t.Fatalf("missing implementation_loop:dev:2 attempt 2 trace; keys=%v", m8StepKeys(traces))
	}
	if dev2Attempt2.Exists["src/partial_m2.go"] {
		t.Errorf("src/partial_m2.go should have been cleaned before dev:2 resume")
	}
	if !dev2Attempt2.Exists[".keel.json"] {
		t.Errorf(".keel.json must survive resume cleanup")
	}
	assertM8TestsLockedInTrace(t, dev2Attempt2, "tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt")

	for _, step := range []string{"implementation_loop:dev:1", "implementation_loop:verify:1", "implementation_loop:fix:1", "implementation_loop:verify:2"} {
		if got := countM8Step(traces, step); got != 1 {
			t.Errorf("%s call count = %d, want 1", step, got)
		}
	}

	assertM8TestsUnlockedOnDisk(t, dir, "tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt")
	gotKeelJSON, err = os.ReadFile(filepath.Join(dir, ".keel.json"))
	if err != nil {
		t.Fatalf(".keel.json missing after resume: %v", err)
	}
	if string(gotKeelJSON) != keelJSONContent {
		t.Errorf(".keel.json changed after resume: got %q, want %q", string(gotKeelJSON), keelJSONContent)
	}

	finalState := readWorkflowState(t, dir)
	if finalState.Status != model.StatusCompleted || finalState.NextStage != model.StageDone || finalState.ExitCode != 0 || finalState.Level != 1 || finalState.TestsLocked {
		t.Errorf("final state = %+v, want completed/done/exit=0/level=1/unlocked", finalState)
	}

	devLogPath := filepath.Join(dir, "dev-log.md")
	for _, heading := range []string{"## m0:", "## m1: Core Parser", "## m1 (fix): Core Parser", "## m2: CLI Wiring"} {
		if got := m8CountOccurrences(t, devLogPath, heading); got != 1 {
			t.Errorf("dev-log.md count(%q) = %d, want 1", heading, got)
		}
	}
	testsLogPath := filepath.Join(dir, "tests-log.md")
	for _, heading := range []string{"## m1: Core Parser", "## m2: CLI Wiring"} {
		if got := m8CountOccurrences(t, testsLogPath, heading); got != 1 {
			t.Errorf("tests-log.md count(%q) = %d, want 1", heading, got)
		}
	}

	wantSubjects := []string{
		"chore(init): add initial spec",
		"docs(arch): add system architecture",
		"docs(plan): add build and test plans",
		"docs(rules): add project llm rules",
		"chore(m0): initialize project setup and stubs",
		"test(m1): add tests for core parser",
		"test(m2): add tests for cli wiring",
		"feat(m1): core parser",
		"fix(m1): resolve verification findings",
		"feat(m2): cli wiring",
	}
	if got := gitCommitSubjects(t, dir); !slices.Equal(got, wantSubjects) {
		t.Errorf("commit subjects = %v, want %v", got, wantSubjects)
	}

	traceCountBeforeNoop := len(traces)
	stateBytesBeforeNoop, err := os.ReadFile(filepath.Join(dir, ".workflow", "state.json"))
	if err != nil {
		t.Fatalf("read state.json before noop: %v", err)
	}
	headBeforeNoop := strings.TrimSpace(m7RunGitRaw(t, dir, "rev-parse", "HEAD"))

	noopCode, _, noopStderr := runM8KeelBin(t, nil,
		"run",
		"--resume",
		"--agy-bin", mock.BinPath,
		"--now", testNowRFC3339,
		dir,
	)
	if noopCode != 0 {
		t.Fatalf("noop resume exit code = %d, want 0; stderr=%s", noopCode, noopStderr)
	}
	if got := len(readM8Traces(t, mock.TracePath)); got != traceCountBeforeNoop {
		t.Errorf("noop resume invoked mock agy: traces %d -> %d", traceCountBeforeNoop, got)
	}
	stateBytesAfterNoop, err := os.ReadFile(filepath.Join(dir, ".workflow", "state.json"))
	if err != nil {
		t.Fatalf("read state.json after noop: %v", err)
	}
	if string(stateBytesAfterNoop) != string(stateBytesBeforeNoop) {
		t.Errorf("noop resume modified state.json")
	}
	if headAfterNoop := strings.TrimSpace(m7RunGitRaw(t, dir, "rev-parse", "HEAD")); headAfterNoop != headBeforeNoop {
		t.Errorf("noop resume changed HEAD: %s -> %s", headBeforeNoop, headAfterNoop)
	}
}

func TestResumeSignalsE2EResumeEdgeCases(t *testing.T) {
	t.Run("missing_and_malformed_state", func(t *testing.T) {
		isolateGitEnv(t, true)
		mock := buildM8MockAgy(t, map[string][]m8MockAttempt{})

		missingDir := newSeedSpecProject(t)
		if code, _, stderr := runM8KeelBin(t, nil, "run", "--resume", "--agy-bin", mock.BinPath, missingDir); code != 2 {
			t.Errorf("missing state.json exit code = %d, want 2; stderr=%s", code, stderr)
		}

		badDir := newSeedSpecProject(t)
		writeFile(t, filepath.Join(badDir, ".workflow", "state.json"), "{invalid json", 0o644)
		if code, _, stderr := runM8KeelBin(t, nil, "run", "--resume", "--agy-bin", mock.BinPath, badDir); code != 1 {
			t.Errorf("malformed state.json exit code = %d, want 1; stderr=%s", code, stderr)
		}
	})

	t.Run("explicit_level_mismatch", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		mock := buildM8MockAgy(t, map[string][]m8MockAttempt{
			"spec_loop:audit:1": {{Stderr: "HTTP 401 unauthorized", ExitCode: 1}},
		})
		code, _, stderr := runM8KeelBin(t, nil, "run", "--level", "1", "--agy-bin", mock.BinPath, "--now", testNowRFC3339, dir)
		if code != 3 {
			t.Fatalf("initial auth halt exit code = %d, want 3; stderr=%s", code, stderr)
		}
		tracesBefore := len(readM8Traces(t, mock.TracePath))
		stateBefore, err := os.ReadFile(filepath.Join(dir, ".workflow", "state.json"))
		if err != nil {
			t.Fatalf("read state.json: %v", err)
		}

		code, _, stderr = runM8KeelBin(t, nil, "run", "--resume", "--level", "0", "--agy-bin", mock.BinPath, dir)
		if code != 2 {
			t.Errorf("explicit --level 0 mismatch exit code = %d, want 2; stderr=%s", code, stderr)
		}
		code, _, stderr = runM8KeelBin(t, map[string]string{"KEEL_LEVEL": "0"}, "run", "--resume", "--agy-bin", mock.BinPath, dir)
		if code != 2 {
			t.Errorf("KEEL_LEVEL=0 mismatch exit code = %d, want 2; stderr=%s", code, stderr)
		}
		if got := len(readM8Traces(t, mock.TracePath)); got != tracesBefore {
			t.Errorf("level mismatch invoked agy: traces %d -> %d", tracesBefore, got)
		}
		stateAfter, err := os.ReadFile(filepath.Join(dir, ".workflow", "state.json"))
		if err != nil {
			t.Fatalf("read state.json after mismatch: %v", err)
		}
		if string(stateAfter) != string(stateBefore) {
			t.Errorf("level mismatch modified state.json")
		}
	})

	t.Run("explicit_spec_iters_mismatch", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		mock := buildM8MockAgy(t, map[string][]m8MockAttempt{
			"spec_loop:audit:1": {{Stderr: "not logged in", ExitCode: 1}},
		})
		code, _, stderr := runM8KeelBin(t, nil, "run", "--spec-iters", "3", "--agy-bin", mock.BinPath, "--now", testNowRFC3339, dir)
		if code != 3 {
			t.Fatalf("initial auth halt exit code = %d, want 3; stderr=%s", code, stderr)
		}
		tracesBefore := len(readM8Traces(t, mock.TracePath))
		code, _, stderr = runM8KeelBin(t, nil, "run", "--resume", "--spec-iters", "2", "--agy-bin", mock.BinPath, dir)
		if code != 2 {
			t.Errorf("explicit --spec-iters mismatch exit code = %d, want 2; stderr=%s", code, stderr)
		}
		if got := len(readM8Traces(t, mock.TracePath)); got != tracesBefore {
			t.Errorf("spec-iters mismatch invoked agy: traces %d -> %d", tracesBefore, got)
		}
	})

	t.Run("manual_commit_branch_switch_and_detached_head", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		mock := buildM8MockAgy(t, map[string][]m8MockAttempt{
			"spec_loop:audit:1": {{Stdout: auditPassJSON}},
			"architecture":      {{Stderr: "not logged in", ExitCode: 1}},
		})
		code, _, stderr := runM8KeelBin(t, nil, "run", "--agy-bin", mock.BinPath, "--now", testNowRFC3339, dir)
		if code != 3 {
			t.Fatalf("initial auth halt exit code = %d, want 3; stderr=%s", code, stderr)
		}
		origState := readWorkflowState(t, dir)
		tracesBefore := len(readM8Traces(t, mock.TracePath))

		m7RunGitRaw(t, dir, "checkout", "-b", "other")
		if code, _, stderr := runM8KeelBin(t, nil, "run", "--resume", "--agy-bin", mock.BinPath, dir); code != 2 {
			t.Errorf("branch switch resume exit code = %d, want 2; stderr=%s", code, stderr)
		}
		if ref := strings.TrimSpace(m7RunGitRaw(t, dir, "symbolic-ref", "--quiet", "HEAD")); ref != "refs/heads/other" {
			t.Errorf("branch ref was overwritten to %q, want refs/heads/other", ref)
		}

		m7RunGitRaw(t, dir, "checkout", "--detach", origState.LastCommitSHA)
		if code, _, stderr := runM8KeelBin(t, nil, "run", "--resume", "--agy-bin", mock.BinPath, dir); code != 2 {
			t.Errorf("detached HEAD resume exit code = %d, want 2; stderr=%s", code, stderr)
		}

		origBranch := strings.TrimPrefix(origState.GitHeadRef, "refs/heads/")
		m7RunGitRaw(t, dir, "checkout", origBranch)
		writeFile(t, filepath.Join(dir, "manual.txt"), "human edit\n", 0o644)
		m7RunGitRaw(t, dir, "add", "--", "manual.txt")
		m7RunGitRaw(t, dir, "-c", "commit.gpgsign=false", "commit", "--no-gpg-sign", "-m", "manual commit")
		manualSHA := strings.TrimSpace(m7RunGitRaw(t, dir, "rev-parse", "HEAD"))

		if code, _, stderr := runM8KeelBin(t, nil, "run", "--resume", "--agy-bin", mock.BinPath, dir); code != 2 {
			t.Errorf("manual commit resume exit code = %d, want 2; stderr=%s", code, stderr)
		}
		if head := strings.TrimSpace(m7RunGitRaw(t, dir, "rev-parse", "HEAD")); head != manualSHA {
			t.Errorf("manual commit wiped: HEAD = %s, want %s", head, manualSHA)
		}
		if !fileExists(filepath.Join(dir, "manual.txt")) {
			t.Errorf("manual.txt was deleted on rejected resume")
		}
		if got := len(readM8Traces(t, mock.TracePath)); got != tracesBefore {
			t.Errorf("rejected resumes invoked agy: traces %d -> %d", tracesBefore, got)
		}
	})

	t.Run("milestones_sha256_mismatch", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		helperDir := t.TempDir()
		manifest := m8DefaultScripts(t, helperDir, false)
		steps := m8BaseSteps(t, manifest)
		steps["rules"] = []m8MockAttempt{{Stderr: "not logged in", ExitCode: 1}}
		mock := buildM8MockAgy(t, steps)

		code, _, stderr := runM8KeelBin(t, nil, "run", "--agy-bin", mock.BinPath, "--now", testNowRFC3339, dir)
		if code != 3 {
			t.Fatalf("initial auth halt exit code = %d, want 3; stderr=%s", code, stderr)
		}
		tracesBefore := len(readM8Traces(t, mock.TracePath))
		writeFile(t, filepath.Join(dir, "milestones.json"), "{}\n", 0o644)

		if code, _, stderr := runM8KeelBin(t, nil, "run", "--resume", "--agy-bin", mock.BinPath, dir); code != 2 {
			t.Errorf("milestones sha mismatch exit code = %d, want 2; stderr=%s", code, stderr)
		}
		if got := len(readM8Traces(t, mock.TracePath)); got != tracesBefore {
			t.Errorf("milestones sha mismatch invoked agy: traces %d -> %d", tracesBefore, got)
		}
	})

	t.Run("exit_4_dirty_spec_resume_and_report_validation", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		helperDir := t.TempDir()
		manifest := m8DefaultScripts(t, helperDir, false)
		steps := m8BaseSteps(t, manifest)
		steps["spec_loop:audit:1"] = []m8MockAttempt{{Stdout: auditOneBlockerJSON}}
		steps["spec_loop:fix:1"] = []m8MockAttempt{{
			Writes: map[string]string{"spec.md": "# Sample Project Spec\n\nInitial requirements.\nRefined once.\n"},
		}}
		steps["spec_loop:final_audit:1"] = []m8MockAttempt{{Stdout: auditOneBlockerJSON}}
		mock := buildM8MockAgy(t, steps)

		code, _, stderr := runM8KeelBin(t, nil, "run", "--spec-iters", "1", "--agy-bin", mock.BinPath, "--now", testNowRFC3339, dir)
		if code != 4 {
			t.Fatalf("dirty spec exit code = %d, want 4; stderr=%s", code, stderr)
		}
		if fileExists(filepath.Join(dir, "architecture.md")) {
			t.Fatalf("architecture.md must not exist on exit 4")
		}
		finalReportPath := filepath.Join(dir, ".workflow", "reports", "spec-audit-final.json")
		savedReport, err := os.ReadFile(finalReportPath)
		if err != nil {
			t.Fatalf("read spec-audit-final.json: %v", err)
		}
		tracesBefore := len(readM8Traces(t, mock.TracePath))

		code, stdout, stderr := runM8KeelBin(t, nil, "run", "--resume", "--agy-bin", mock.BinPath, "--now", testNowRFC3339, dir)
		if code != 4 {
			t.Errorf("exit-4 resume without allow-dirty-spec code = %d, want 4; stderr=%s", code, stderr)
		}
		if !strings.Contains(stdout+stderr, "B1") && !strings.Contains(stdout+stderr, "missing timeout rule") {
			t.Errorf("exit-4 resume output missing blocker summary: stdout=%q stderr=%q", stdout, stderr)
		}

		writeFile(t, finalReportPath, "{corrupt json", 0o644)
		if code, _, stderr := runM8KeelBin(t, nil, "run", "--resume", "--allow-dirty-spec", "--agy-bin", mock.BinPath, dir); code != 2 {
			t.Errorf("corrupt spec-audit-final.json exit code = %d, want 2; stderr=%s", code, stderr)
		}

		if err := os.Remove(finalReportPath); err != nil {
			t.Fatalf("remove spec-audit-final.json: %v", err)
		}
		if code, _, stderr := runM8KeelBin(t, nil, "run", "--resume", "--allow-dirty-spec", "--agy-bin", mock.BinPath, dir); code != 2 {
			t.Errorf("missing spec-audit-final.json exit code = %d, want 2; stderr=%s", code, stderr)
		}
		if got := len(readM8Traces(t, mock.TracePath)); got != tracesBefore {
			t.Errorf("invalid exit-4 resumes invoked agy: traces %d -> %d", tracesBefore, got)
		}

		writeFile(t, finalReportPath, string(savedReport), 0o644)
		code, _, stderr = runM8KeelBin(t, nil, "run", "--resume", "--allow-dirty-spec", "--agy-bin", mock.BinPath, "--now", testNowRFC3339, dir)
		if code != 0 {
			t.Fatalf("exit-4 resume with --allow-dirty-spec code = %d, want 0; stderr=%s", code, stderr)
		}
		traces := readM8Traces(t, mock.TracePath)
		for _, step := range []string{"spec_loop:audit:1", "spec_loop:fix:1", "spec_loop:final_audit:1"} {
			if got := countM8Step(traces, step); got != 1 {
				t.Errorf("%s re-ran on --resume --allow-dirty-spec: count = %d, want 1", step, got)
			}
		}
		if got := countM8Step(traces, "architecture"); got != 1 {
			t.Errorf("architecture call count = %d, want 1", got)
		}
	})

	t.Run("fix_substep_missing_or_corrupt_report", func(t *testing.T) {
		isolateGitEnv(t, true)
		specDir := newSeedSpecProject(t)
		specMock := buildM8MockAgy(t, map[string][]m8MockAttempt{
			"spec_loop:audit:1": {{Stdout: auditOneBlockerJSON}},
			"spec_loop:fix:1":   {{Stderr: "not logged in", ExitCode: 1}},
		})
		code, _, stderr := runM8KeelBin(t, nil, "run", "--agy-bin", specMock.BinPath, "--now", testNowRFC3339, specDir)
		if code != 3 {
			t.Fatalf("spec fix auth halt exit code = %d, want 3; stderr=%s", code, stderr)
		}
		specReport := filepath.Join(specDir, ".workflow", "reports", "spec-audit-1.json")
		tracesBefore := len(readM8Traces(t, specMock.TracePath))

		writeFile(t, specReport, `{"status":"fail","blockers":"bad","nits":[]}`, 0o644)
		if code, _, stderr := runM8KeelBin(t, nil, "run", "--resume", "--agy-bin", specMock.BinPath, specDir); code != 2 {
			t.Errorf("corrupt spec-audit-1.json exit code = %d, want 2; stderr=%s", code, stderr)
		}
		if err := os.Remove(specReport); err != nil {
			t.Fatalf("remove spec-audit-1.json: %v", err)
		}
		if code, _, stderr := runM8KeelBin(t, nil, "run", "--resume", "--agy-bin", specMock.BinPath, specDir); code != 2 {
			t.Errorf("missing spec-audit-1.json exit code = %d, want 2; stderr=%s", code, stderr)
		}
		if got := len(readM8Traces(t, specMock.TracePath)); got != tracesBefore {
			t.Errorf("missing/corrupt spec-audit-1.json invoked agy: %d -> %d", tracesBefore, got)
		}

		implDir := newSeedSpecProject(t)
		helperDir := t.TempDir()
		manifest := m8DefaultScripts(t, helperDir, false)
		steps := m8BaseSteps(t, manifest)
		steps["implementation_loop:verify:1"] = []m8MockAttempt{{Stdout: auditOneBlockerJSON}}
		steps["implementation_loop:fix:1"] = []m8MockAttempt{{Stderr: "not logged in", ExitCode: 1}}
		implMock := buildM8MockAgy(t, steps)

		code, _, stderr = runM8KeelBin(t, nil, "run", "--level", "1", "--agy-bin", implMock.BinPath, "--now", testNowRFC3339, implDir)
		if code != 3 {
			t.Fatalf("impl fix auth halt exit code = %d, want 3; stderr=%s", code, stderr)
		}
		verifyReport := filepath.Join(implDir, ".workflow", "reports", "verify-m1.json")
		tracesBefore = len(readM8Traces(t, implMock.TracePath))
		if err := os.Remove(verifyReport); err != nil {
			t.Fatalf("remove verify-m1.json: %v", err)
		}
		if code, _, stderr := runM8KeelBin(t, nil, "run", "--resume", "--agy-bin", implMock.BinPath, implDir); code != 2 {
			t.Errorf("missing verify-m1.json exit code = %d, want 2; stderr=%s", code, stderr)
		}
		if got := len(readM8Traces(t, implMock.TracePath)); got != tracesBefore {
			t.Errorf("missing verify-m1.json invoked agy: %d -> %d", tracesBefore, got)
		}
	})
}

func TestResumeSignalsE2EConcurrencyAndSubcommands(t *testing.T) {
	isolateGitEnv(t, true)
	dir := newSeedSpecProject(t)
	helperDir := t.TempDir()
	readyFile := filepath.Join(helperDir, "dev1.ready")
	releaseFile := filepath.Join(helperDir, "dev1.release")

	manifest := m8DefaultScripts(t, helperDir, false)
	steps := m8BaseSteps(t, manifest)
	steps["implementation_loop:dev:1"] = []m8MockAttempt{{
		ReadyFile: readyFile,
		WaitFile:  releaseFile,
		Writes:    map[string]string{"src/m1.go": "package src\n\nfunc Parse() string { return \"ok\" }\n"},
		Stdout:    m7ReportJSON(t, "Implemented core parser logic.", "src/m1.go", "Core parser implementation", "Returns deterministic token."),
	}}
	mock := buildM8MockAgy(t, steps)

	cmd, _, firstStderr := startM8KeelBin(t, nil,
		"run",
		"--level", "0",
		"--agy-bin", mock.BinPath,
		"--now", testNowRFC3339,
		dir,
	)
	done := startM8KeelDone(cmd)
	waitM8File(t, readyFile, done, firstStderr, 20*time.Second)

	tracesDuringLock := len(readM8Traces(t, mock.TracePath))
	code2, _, stderr2 := runM8KeelBin(t, nil, "run", "--level", "0", "--agy-bin", mock.BinPath, dir)
	if code2 != 2 {
		t.Errorf("concurrent keel run exit code = %d, want 2; stderr=%s", code2, stderr2)
	}
	if got := len(readM8Traces(t, mock.TracePath)); got != tracesDuringLock {
		t.Errorf("concurrent keel run invoked agy: traces %d -> %d", tracesDuringLock, got)
	}

	statusCode, statusJSON, statusErr := runM8KeelBin(t, nil, "status", "--json", dir)
	if statusCode != 0 {
		t.Fatalf("status --json while locked exit code = %d, want 0; stderr=%s", statusCode, statusErr)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(statusJSON), &parsed); err != nil {
		t.Fatalf("invalid status --json: %v\n%s", err, statusJSON)
	}
	requiredKeys := []string{
		"status", "exit_code", "level", "next_stage", "next_spec_iter",
		"next_milestone", "next_substep", "last_commit_sha",
		"tests_locked_state", "tests_locked_fs", "updated_at", "last_error",
	}
	for _, key := range requiredKeys {
		if _, ok := parsed[key]; !ok {
			t.Errorf("status --json missing key %q in %s", key, statusJSON)
		}
	}
	if parsed["status"] != string(model.StatusRunning) {
		t.Errorf("status = %v, want running", parsed["status"])
	}
	if parsed["next_stage"] != string(model.StageImplementationLoop) {
		t.Errorf("next_stage = %v, want implementation_loop", parsed["next_stage"])
	}
	if parsed["tests_locked_state"] != true {
		t.Errorf("tests_locked_state = %v, want true", parsed["tests_locked_state"])
	}
	if parsed["tests_locked_fs"] != true {
		t.Errorf("tests_locked_fs = %v, want true", parsed["tests_locked_fs"])
	}

	humanCode, humanOut, humanErr := runM8KeelBin(t, nil, "status", dir)
	if humanCode != 0 {
		t.Errorf("human status while locked exit code = %d, want 0; stderr=%s", humanCode, humanErr)
	}
	if !strings.Contains(humanOut, "status: running") || !strings.Contains(humanOut, "tests_locked_fs: true") {
		t.Errorf("human status unexpected output:\n%s", humanOut)
	}

	writeFile(t, releaseFile, "go\n", 0o644)
	if err := <-done; err != nil {
		t.Fatalf("first keel run failed: %v; stderr=%s", err, firstStderr.String())
	}

	for _, rel := range []string{"tests/m1_test.txt", "tests/sub/m2_test.txt", "tests/sub", "tests"} {
		mode := os.FileMode(0o444)
		if rel == "tests/sub" || rel == "tests" {
			mode = 0o555
		}
		if err := os.Chmod(filepath.Join(dir, rel), mode); err != nil {
			t.Fatalf("chmod %s: %v", rel, err)
		}
	}
	t.Cleanup(func() {
		for _, rel := range []string{"tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt"} {
			mode := os.FileMode(0o644)
			if rel == "tests" || rel == "tests/sub" {
				mode = 0o755
			}
			_ = os.Chmod(filepath.Join(dir, rel), mode)
		}
	})

	if code, _, stderr := runM8KeelBin(t, nil, "unlock", dir); code != 0 {
		t.Fatalf("keel unlock exit code = %d, want 0; stderr=%s", code, stderr)
	}
	assertM8TestsUnlockedOnDisk(t, dir, "tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt")
	if code, _, stderr := runM8KeelBin(t, nil, "unlock", dir); code != 0 {
		t.Fatalf("second idempotent keel unlock exit code = %d, want 0; stderr=%s", code, stderr)
	}

	noTestsDir := t.TempDir()
	if code, out, stderr := runM8KeelBin(t, nil, "unlock", noTestsDir); code != 0 {
		t.Errorf("unlock without tests/ exit code = %d, want 0; stderr=%s", code, stderr)
	} else if strings.TrimSpace(out+stderr) == "" {
		t.Errorf("unlock without tests/ expected notice output")
	}
}

func TestResumeSignalsE2EFullLevel0Run(t *testing.T) {
	isolateGitEnv(t, true)
	dir := newSeedSpecProject(t)
	helperDir := t.TempDir()
	manifest := m8DefaultScripts(t, helperDir, true)
	steps := m8BaseSteps(t, manifest)
	steps["spec_loop:audit:1"] = []m8MockAttempt{{Stdout: auditOneBlockerJSON}}
	steps["spec_loop:fix:1"] = []m8MockAttempt{{
		Writes: map[string]string{"spec.md": "# Sample Project Spec\n\nInitial requirements.\nExplicit timeout defined.\n"},
	}}
	steps["spec_loop:audit:2"] = []m8MockAttempt{{Stdout: auditPassJSON}}
	mock := buildM8MockAgy(t, steps)

	code, _, stderr := runM8KeelBin(t, nil,
		"run",
		"--level", "0",
		"--spec-iters", "3",
		"--agy-bin", mock.BinPath,
		"--now", testNowRFC3339,
		dir,
	)
	if code != 0 {
		t.Fatalf("level 0 e2e exit code = %d, want 0; stderr=%s", code, stderr)
	}

	traces := readM8Traces(t, mock.TracePath)
	for _, tr := range traces {
		assertM8AgyContractFlags(t, tr)
	}
	if got := countM8Step(traces, "spec_loop:audit:3"); got != 0 {
		t.Errorf("spec_loop:audit:3 ran %d times, want 0 after early exit", got)
	}
	if got := countM8Step(traces, "spec_loop:final_audit:3"); got != 0 {
		t.Errorf("spec_loop:final_audit:3 ran %d times, want 0", got)
	}

	for _, cache := range []string{"tests/.runner_cache_m1", "tests/sub/.runner_cache_m2"} {
		if fileExists(filepath.Join(dir, cache)) {
			t.Errorf("runner cache %s was not cleaned before lock_tests", cache)
		}
	}
	assertM8TestsUnlockedOnDisk(t, dir, "tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt")

	state := readWorkflowState(t, dir)
	if state.Status != model.StatusCompleted || state.NextStage != model.StageDone || state.ExitCode != 0 || state.Level != 0 || state.TestsLocked {
		t.Errorf("final state = %+v, want completed/done/exit=0/level=0/unlocked", state)
	}
	if state.UpdatedAt != testNowRFC3339 {
		t.Errorf("updated_at = %q, want %q", state.UpdatedAt, testNowRFC3339)
	}

	m8AssertRulesHeader(t, dir)

	devLogPath := filepath.Join(dir, "dev-log.md")
	for _, heading := range []string{"## m0:", "## m1: Core Parser", "## m2: CLI Wiring"} {
		if got := m8CountOccurrences(t, devLogPath, heading); got != 1 {
			t.Errorf("dev-log.md count(%q) = %d, want 1", heading, got)
		}
	}
	if got := m8CountOccurrences(t, devLogPath, "(fix):"); got != 0 {
		t.Errorf("dev-log.md contains unexpected (fix) entry at level 0")
	}
	if got := m8CountOccurrences(t, devLogPath, "2026-12-24"); got != 0 {
		t.Errorf("dev-log.md must omit wall-clock timestamps")
	}

	testsLogPath := filepath.Join(dir, "tests-log.md")
	for _, heading := range []string{"## m1: Core Parser", "## m2: CLI Wiring"} {
		if got := m8CountOccurrences(t, testsLogPath, heading); got != 1 {
			t.Errorf("tests-log.md count(%q) = %d, want 1", heading, got)
		}
	}
	if got := m8CountOccurrences(t, testsLogPath, "2026-12-24"); got != 0 {
		t.Errorf("tests-log.md must omit wall-clock timestamps")
	}

	wantSubjects := []string{
		"chore(init): add initial spec",
		"docs(spec): apply audit iteration 1",
		"docs(arch): add system architecture",
		"docs(plan): add build and test plans",
		"docs(rules): add project llm rules",
		"chore(m0): initialize project setup and stubs",
		"test(m1): add tests for core parser",
		"test(m2): add tests for cli wiring",
		"feat(m1): core parser",
		"feat(m2): cli wiring",
	}
	gotSubjects := gitCommitSubjects(t, dir)
	if !slices.Equal(gotSubjects, wantSubjects) {
		t.Errorf("commit subjects = %v, want %v", gotSubjects, wantSubjects)
	}
	m8AssertNoLongDashesAndLength(t, gotSubjects)

	datesOut := strings.TrimSpace(m7RunGitRaw(t, dir, "log", "--format=%aI|%cI"))
	for _, line := range strings.Split(datesOut, "\n") {
		if line != testNowRFC3339+"|"+testNowRFC3339 {
			t.Errorf("commit dates = %q, want %s|%s", line, testNowRFC3339, testNowRFC3339)
		}
	}
}

func TestResumeSignalsE2EFullLevel1Run(t *testing.T) {
	isolateGitEnv(t, true)
	dir := newSeedSpecProject(t)
	helperDir := t.TempDir()
	manifest := m8DefaultScripts(t, helperDir, false)
	steps := m8BaseSteps(t, manifest)
	steps["spec_loop:audit:1"] = []m8MockAttempt{{Stdout: auditOneBlockerJSON}}
	steps["spec_loop:fix:1"] = []m8MockAttempt{{
		Writes: map[string]string{"spec.md": "# Sample Project Spec\n\nInitial requirements.\nExplicit timeout defined.\n"},
	}}
	steps["spec_loop:audit:2"] = []m8MockAttempt{{Stdout: auditPassJSON}}
	steps["implementation_loop:verify:1"] = []m8MockAttempt{{
		ReadFiles: []string{".workflow/reports/diff-m1.patch"},
		Stdout:    auditOneBlockerJSON,
	}}
	steps["implementation_loop:fix:1"] = []m8MockAttempt{{
		Writes: map[string]string{"src/m1.go": "package src\n\nfunc Parse() string { return \"fixed\" }\n"},
		Stdout: m7ReportJSON(t, "Resolved m1 verification finding.", "src/m1.go", "Core parser timeout fix", "Enforced explicit timeout rule."),
	}}
	steps["implementation_loop:verify:2"] = []m8MockAttempt{{
		ReadFiles: []string{".workflow/reports/diff-m2.patch"},
		Stdout:    auditPassJSON,
	}}
	mock := buildM8MockAgy(t, steps)

	code, _, stderr := runM8KeelBin(t, nil,
		"run",
		"--level", "1",
		"--spec-iters", "3",
		"--agy-bin", mock.BinPath,
		"--now", testNowRFC3339,
		dir,
	)
	if code != 0 {
		t.Fatalf("level 1 e2e exit code = %d, want 0; stderr=%s", code, stderr)
	}

	traces := readM8Traces(t, mock.TracePath)
	for _, tr := range traces {
		assertM8AgyContractFlags(t, tr)
	}

	wantOrder := []string{
		"spec_loop:audit:1",
		"spec_loop:fix:1",
		"spec_loop:audit:2",
		"architecture",
		"planning",
		"rules",
		"milestone_0",
		"test_milestones:1",
		"test_milestones:2",
		"implementation_loop:dev:1",
		"implementation_loop:verify:1",
		"implementation_loop:fix:1",
		"implementation_loop:dev:2",
		"implementation_loop:verify:2",
	}
	if gotOrder := m8StepKeys(traces); !slices.Equal(gotOrder, wantOrder) {
		t.Errorf("trace order = %v, want %v", gotOrder, wantOrder)
	}

	verify2, ok := findM8Trace(traces, "implementation_loop:verify:2", 1)
	if !ok {
		t.Fatalf("missing implementation_loop:verify:2 trace")
	}
	diffM2 := verify2.FileContents[".workflow/reports/diff-m2.patch"]
	if !strings.Contains(diffM2, "src/m2.go") {
		t.Errorf("diff-m2.patch missing src/m2.go:\n%s", diffM2)
	}
	if strings.Contains(diffM2, "src/m1.go") {
		t.Errorf("diff-m2.patch should diff fix(m1)..HEAD and exclude src/m1.go:\n%s", diffM2)
	}
	prompt2, ok := findArgValue(verify2.Args, "-p")
	if !ok {
		t.Fatalf("verify:2 missing -p prompt")
	}
	if !strings.Contains(prompt2, "diff-m2.patch") {
		t.Errorf("verify:2 prompt should reference diff-m2.patch: %s", prompt2)
	}
	if strings.Contains(prompt2, "func RunCLI() string") {
		t.Errorf("verify:2 prompt must not inline patch contents in argv")
	}

	assertM8TestsUnlockedOnDisk(t, dir, "tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt")
	m8AssertRulesHeader(t, dir)

	devLogPath := filepath.Join(dir, "dev-log.md")
	for _, heading := range []string{"## m0:", "## m1: Core Parser", "## m1 (fix): Core Parser", "## m2: CLI Wiring"} {
		if got := m8CountOccurrences(t, devLogPath, heading); got != 1 {
			t.Errorf("dev-log.md count(%q) = %d, want 1", heading, got)
		}
	}
	testsLogPath := filepath.Join(dir, "tests-log.md")
	for _, heading := range []string{"## m1: Core Parser", "## m2: CLI Wiring"} {
		if got := m8CountOccurrences(t, testsLogPath, heading); got != 1 {
			t.Errorf("tests-log.md count(%q) = %d, want 1", heading, got)
		}
	}

	wantSubjects := []string{
		"chore(init): add initial spec",
		"docs(spec): apply audit iteration 1",
		"docs(arch): add system architecture",
		"docs(plan): add build and test plans",
		"docs(rules): add project llm rules",
		"chore(m0): initialize project setup and stubs",
		"test(m1): add tests for core parser",
		"test(m2): add tests for cli wiring",
		"feat(m1): core parser",
		"fix(m1): resolve verification findings",
		"feat(m2): cli wiring",
	}
	gotSubjects := gitCommitSubjects(t, dir)
	if !slices.Equal(gotSubjects, wantSubjects) {
		t.Errorf("commit subjects = %v, want %v", gotSubjects, wantSubjects)
	}
	m8AssertNoLongDashesAndLength(t, gotSubjects)
}

func TestResumeSignalsE2EPromptArgvBudgetUnder512KiBStderr(t *testing.T) {
	t.Run("dev_build_cmd_512kib_stderr", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		helperDir := t.TempDir()
		stderrFile := filepath.Join(helperDir, "512k.stderr")
		m8GenerateSizedFile(t, stderrFile, 512*1024)

		buildScript := m6WriteScript(t, helperDir, "build.sh",
			"if test -f src/m1_bad.go; then cat "+m6ShellQuote(stderrFile)+" >&2; exit 1; fi\ntest -f src/stub.go\n",
		)
		lintScript := m6WriteScript(t, helperDir, "lint.sh", "exit 0\n")
		m1TestScript := m6WriteScript(t, helperDir, "m1_test.sh", "test -f src/m1.go\n")
		m2TestScript := m6WriteScript(t, helperDir, "m2_test.sh", "test -f src/m2.go\n")
		fullTestScript := m6WriteScript(t, helperDir, "full_test.sh", "test -f src/m1.go && test -f src/m2.go\n")
		manifest := m7TwoMilestoneManifest(
			m6ShellQuote(buildScript),
			m6ShellQuote(lintScript),
			m6ShellQuote(m1TestScript),
			m6ShellQuote(m2TestScript),
			m6ShellQuote(fullTestScript),
		)

		steps := m8BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m8MockAttempt{
			{
				Writes: map[string]string{"src/m1_bad.go": "package src\n"},
				Stdout: m7ReportJSON(t, "Attempt 1 with build failure.", "src/m1_bad.go", "Broken parser file", "Triggers 512 KiB stderr build failure."),
			},
			{
				Deletes: []string{"src/m1_bad.go"},
				Writes:  map[string]string{"src/m1.go": "package src\n\nfunc Parse() string { return \"ok\" }\n"},
				Stdout:  m7ReportJSON(t, "Fixed parser after build failure.", "src/m1.go", "Core parser implementation", "Removed broken file and implemented Parse."),
			},
		}
		mock := buildM8MockAgy(t, steps)

		code, _, stderr := runM8KeelBin(t, nil,
			"run",
			"--level", "0",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%s", code, stderr)
		}

		traces := readM8Traces(t, mock.TracePath)
		for _, tr := range traces {
			assertM8AgyContractFlags(t, tr)
		}
		retryTrace, ok := findM8Trace(traces, "implementation_loop:dev:1", 2)
		if !ok {
			t.Fatalf("missing implementation_loop:dev:1 attempt 2 trace")
		}
		prompt, ok := findArgValue(retryTrace.Args, "-p")
		if !ok {
			t.Fatalf("retry attempt missing -p flag")
		}
		if len(prompt) > 32768 {
			t.Errorf("retry -p prompt bytes = %d, want <= 32768", len(prompt))
		}
		if !strings.Contains(prompt, ".workflow/logs/") {
			t.Errorf("retry prompt missing .workflow/logs/ reference:\n%s", prompt)
		}
		if strings.Contains(prompt, "M8_STDERR_HEAD_MARKER") {
			t.Errorf("retry prompt unexpectedly contains dropped head of 512 KiB stderr")
		}

		logEntries, err := os.ReadDir(filepath.Join(dir, ".workflow", "logs"))
		if err != nil {
			t.Fatalf("read .workflow/logs: %v", err)
		}
		foundFullLog := false
		for _, ent := range logEntries {
			if ent.IsDir() {
				continue
			}
			raw, readErr := os.ReadFile(filepath.Join(dir, ".workflow", "logs", ent.Name()))
			if readErr != nil {
				continue
			}
			if len(raw) >= 512*1024 && bytes.Contains(raw, []byte("M8_STDERR_HEAD_MARKER")) && bytes.Contains(raw, []byte("M8_STDERR_TAIL_MARKER")) {
				foundFullLog = true
				break
			}
		}
		if !foundFullLog {
			t.Errorf("expected full >=512 KiB stderr log with head and tail markers under .workflow/logs/")
		}
	})

	t.Run("agy_crash_512kib_stderr", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		helperDir := t.TempDir()
		manifest := m8DefaultScripts(t, helperDir, false)
		steps := m8BaseSteps(t, manifest)
		steps["implementation_loop:dev:1"] = []m8MockAttempt{
			{
				StderrBytes: 512 * 1024,
				ExitCode:    1,
			},
			{
				Writes: map[string]string{"src/m1.go": "package src\n\nfunc Parse() string { return \"ok\" }\n"},
				Stdout: m7ReportJSON(t, "Implemented core parser after retry.", "src/m1.go", "Core parser implementation", "Returns deterministic token."),
			},
		}
		mock := buildM8MockAgy(t, steps)

		code, _, stderr := runM8KeelBin(t, nil,
			"run",
			"--level", "0",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%s", code, stderr)
		}

		traces := readM8Traces(t, mock.TracePath)
		for _, tr := range traces {
			assertM8AgyContractFlags(t, tr)
		}
		retryTrace, ok := findM8Trace(traces, "implementation_loop:dev:1", 2)
		if !ok {
			t.Fatalf("missing implementation_loop:dev:1 attempt 2 trace")
		}
		prompt, ok := findArgValue(retryTrace.Args, "-p")
		if !ok {
			t.Fatalf("retry attempt missing -p flag")
		}
		if len(prompt) > 32768 {
			t.Errorf("retry -p prompt bytes = %d, want <= 32768", len(prompt))
		}
		if !strings.Contains(prompt, ".workflow/logs/") {
			t.Errorf("retry prompt missing .workflow/logs/ reference:\n%s", prompt)
		}
	})
}
