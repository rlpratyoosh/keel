package tests

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/rlpratyoosh/keel/internal/model"
)

const m6MockAgySource = `package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

type mockAttempt struct {
	Writes        map[string]string ` + "`json:\"writes\"`" + `
	Deletes       []string          ` + "`json:\"deletes\"`" + `
	RequireExists []string          ` + "`json:\"require_exists\"`" + `
	CheckExists   []string          ` + "`json:\"check_exists\"`" + `
	GitCmds       [][]string        ` + "`json:\"git_cmds\"`" + `
	Stdout        string            ` + "`json:\"stdout\"`" + `
	Stderr        string            ` + "`json:\"stderr\"`" + `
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
	StepKey       string            ` + "`json:\"step_key\"`" + `
	Attempt       int               ` + "`json:\"attempt\"`" + `
	Cwd           string            ` + "`json:\"cwd\"`" + `
	Args          []string          ` + "`json:\"args\"`" + `
	State         stateCursor       ` + "`json:\"state\"`" + `
	Exists        map[string]bool   ` + "`json:\"exists\"`" + `
	TestsModes    map[string]uint32 ` + "`json:\"tests_modes\"`" + `
	MissingReq    []string          ` + "`json:\"missing_req\"`" + `
}

func main() {
	mockDir := os.Getenv("KEEL_M6_MOCK_DIR")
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

	var missingReq []string
	for _, rel := range action.RequireExists {
		if _, statErr := os.Stat(filepath.Join(cwd, rel)); statErr != nil {
			missingReq = append(missingReq, rel)
		}
	}

	testsModes := map[string]uint32{}
	testsRoot := filepath.Join(cwd, "tests")
	if _, statErr := os.Stat(testsRoot); statErr == nil {
		_ = filepath.WalkDir(testsRoot, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			info, err := os.Lstat(path)
			if err != nil {
				return nil
			}
			rel, err := filepath.Rel(cwd, path)
			if err != nil {
				return nil
			}
			testsModes[filepath.ToSlash(rel)] = uint32(info.Mode().Perm())
			return nil
		})
	}

	entry := traceEntry{
		StepKey:    stepKey,
		Attempt:    attemptNum,
		Cwd:        cwd,
		Args:       os.Args[1:],
		State:      cur,
		Exists:     exists,
		TestsModes: testsModes,
		MissingReq: missingReq,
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

	for _, gitArgs := range action.GitCmds {
		cmd := exec.Command("git", gitArgs...)
		cmd.Dir = cwd
		cmd.Env = append(os.Environ(),
			"GIT_DIR="+filepath.Join(cwd, ".git"),
			"GIT_WORK_TREE="+cwd,
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_CONFIG_NOSYSTEM=1",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "mock-agy git %v: %v: %s\n", gitArgs, err, string(out))
			os.Exit(2)
		}
	}

	if action.Stdout != "" {
		_, _ = os.Stdout.WriteString(action.Stdout)
	}
	if action.Stderr != "" {
		_, _ = os.Stderr.WriteString(action.Stderr)
	}
	os.Exit(action.ExitCode)
}
`

type m6MockAttempt struct {
	Writes        map[string]string `json:"writes,omitempty"`
	Deletes       []string          `json:"deletes,omitempty"`
	RequireExists []string          `json:"require_exists,omitempty"`
	CheckExists   []string          `json:"check_exists,omitempty"`
	GitCmds       [][]string        `json:"git_cmds,omitempty"`
	Stdout        string            `json:"stdout,omitempty"`
	Stderr        string            `json:"stderr,omitempty"`
	ExitCode      int               `json:"exit_code"`
}

type m6MockScenario struct {
	Steps   map[string][]m6MockAttempt `json:"steps"`
	Default m6MockAttempt              `json:"default"`
}

type m6MockTrace struct {
	StepKey    string              `json:"step_key"`
	Attempt    int                 `json:"attempt"`
	Cwd        string              `json:"cwd"`
	Args       []string            `json:"args"`
	State      model.WorkflowState `json:"state"`
	Exists     map[string]bool     `json:"exists"`
	TestsModes map[string]uint32   `json:"tests_modes"`
	MissingReq []string            `json:"missing_req"`
}

type m6MockEnv struct {
	Dir       string
	BinPath   string
	TracePath string
}

var (
	m6MockBinOnce sync.Once
	m6MockBinPath string
	m6MockBinErr  error
)

func getM6MockBinary(t *testing.T) string {
	t.Helper()
	m6MockBinOnce.Do(func() {
		dir, err := os.MkdirTemp("", "keel-m6-mock-bin-*")
		if err != nil {
			m6MockBinErr = err
			return
		}
		srcPath := filepath.Join(dir, "main.go")
		binPath := filepath.Join(dir, "mock-agy-bin")
		if err := os.WriteFile(srcPath, []byte(m6MockAgySource), 0o644); err != nil {
			m6MockBinErr = err
			return
		}
		cmd := exec.Command("go", "build", "-o", binPath, srcPath)
		if out, err := cmd.CombinedOutput(); err != nil {
			m6MockBinErr = fmt.Errorf("compile m6 mock-agy: %w\n%s", err, string(out))
			return
		}
		m6MockBinPath = binPath
	})
	if m6MockBinErr != nil {
		t.Fatalf("%v", m6MockBinErr)
	}
	return m6MockBinPath
}

func buildM6MockAgy(t *testing.T, steps map[string][]m6MockAttempt) m6MockEnv {
	t.Helper()
	cachedBin := getM6MockBinary(t)
	mockDir := t.TempDir()
	binPath := filepath.Join(mockDir, "mock-agy")
	scenarioPath := filepath.Join(mockDir, "scenario.json")
	tracePath := filepath.Join(mockDir, "trace.jsonl")

	scenario := m6MockScenario{
		Steps: steps,
		Default: m6MockAttempt{
			Stderr:   "not logged in\n",
			ExitCode: 1,
		},
	}
	raw, err := json.Marshal(scenario)
	if err != nil {
		t.Fatalf("marshal m6 mock scenario: %v", err)
	}
	writeFile(t, scenarioPath, string(raw), 0o644)

	wrapper := "#!/bin/sh\nKEEL_M6_MOCK_DIR=" + m6ShellQuote(mockDir) + " exec " + m6ShellQuote(cachedBin) + " \"$@\"\n"
	writeFile(t, binPath, wrapper, 0o755)
	return m6MockEnv{
		Dir:       mockDir,
		BinPath:   binPath,
		TracePath: tracePath,
	}
}

func readM6Traces(t *testing.T, tracePath string) []m6MockTrace {
	t.Helper()
	f, err := os.Open(tracePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("open trace %s: %v", tracePath, err)
	}
	defer f.Close()

	var traces []m6MockTrace
	sc := bufio.NewScanner(f)
	buf := make([]byte, 0, 64*1024)
	sc.Buffer(buf, 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var entry m6MockTrace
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

func countM6Step(traces []m6MockTrace, stepKey string) int {
	n := 0
	for _, tr := range traces {
		if tr.StepKey == stepKey {
			n++
		}
	}
	return n
}

func findM6Trace(traces []m6MockTrace, stepKey string, attempt int) (m6MockTrace, bool) {
	for _, tr := range traces {
		if tr.StepKey == stepKey && tr.Attempt == attempt {
			return tr, true
		}
	}
	return m6MockTrace{}, false
}

func m6ReportJSON(summary, keyPath, keyResp, decision string) string {
	report := model.MilestoneReport{
		Summary: summary,
		KeyFiles: []model.KeyFile{
			{
				Path:           keyPath,
				Responsibility: keyResp,
			},
		},
		ContractsAndDecisions: []string{decision},
	}
	raw, err := json.Marshal(report)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func m6MilestonesJSON(manifest model.MilestonesManifest) string {
	raw, err := json.Marshal(manifest)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func m6BaseManifest(buildCmd, lintCmd, testCompileCmd, testCmd1, testCmd2 string) model.MilestonesManifest {
	return model.MilestonesManifest{
		BuildCmd:       buildCmd,
		LintCmd:        lintCmd,
		TestCompileCmd: testCompileCmd,
		FullTestCmd:    "true",
		Milestones: []model.Milestone{
			{
				ID:            1,
				Tag:           "m1",
				Title:         "Core Parser",
				TestCmd:       testCmd1,
				CommitSummary: "core parser",
			},
			{
				ID:            2,
				Tag:           "m2",
				Title:         "CLI Wiring",
				TestCmd:       testCmd2,
				CommitSummary: "cli wiring",
			},
		},
	}
}

func m6SingleMilestoneManifest(buildCmd, lintCmd, testCompileCmd, testCmd1 string) model.MilestonesManifest {
	return model.MilestonesManifest{
		BuildCmd:       buildCmd,
		LintCmd:        lintCmd,
		TestCompileCmd: testCompileCmd,
		FullTestCmd:    "true",
		Milestones: []model.Milestone{
			{
				ID:            1,
				Tag:           "m1",
				Title:         "Core Parser",
				TestCmd:       testCmd1,
				CommitSummary: "core parser",
			},
		},
	}
}

func m6ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func m6WriteScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	writeFile(t, p, "#!/bin/sh\n"+body+"\n", 0o755)
	return p
}

func m6BaseSteps(manifest model.MilestonesManifest) map[string][]m6MockAttempt {
	planMD := validPlanMD
	testsPlanMD := validTestsPlanMD
	if len(manifest.Milestones) == 1 {
		planMD = "# Build Plan\n\n## Overview\n\nSingle-milestone plan.\n\n## m0: Setup and Stubs\n\nSetup repo and stubs.\n\n## m1: Core Parser\n\nBuild parser.\n"
		testsPlanMD = "# Test Plan\n\n## Overview\n\nSingle-milestone test plan.\n\n## m1: Core Parser\n\nParser tests.\n"
	}
	return map[string][]m6MockAttempt{
		"spec_loop:audit:1": {{Stdout: auditPassJSON}},
		"architecture":      {{Writes: map[string]string{"architecture.md": validArchMD}}},
		"planning": {{Writes: map[string]string{
			"plan.md":         planMD,
			"tests-plan.md":   testsPlanMD,
			"milestones.json": m6MilestonesJSON(manifest),
		}}},
		"rules": {{Stdout: validRulesDocJSON}},
	}
}

func m6CleanMilestone0Attempt() m6MockAttempt {
	return m6MockAttempt{
		Writes: map[string]string{
			".gitignore":  ".workflow/\n.keel.json\nbuild.out\n",
			"src/stub.go": "package src\n",
		},
		Stdout: m6ReportJSON(
			"Initialized project layout, build ignores, and compilable stubs.",
			"src/stub.go",
			"Initial package stub",
			"Ignore build.out so build artifacts stay untracked.",
		),
	}
}

func m6GitShowNameOnly(t *testing.T, dir, rev string) []string {
	t.Helper()
	out := runGit(t, dir, "show", "--pretty=format:", "--name-only", rev)
	if out == "" {
		return nil
	}
	var names []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			names = append(names, line)
		}
	}
	slices.Sort(names)
	return names
}

func m6CommitSHAForSubject(t *testing.T, dir, subject string) string {
	t.Helper()
	out := runGit(t, dir, "log", "--format=%H %s")
	for _, line := range strings.Split(out, "\n") {
		sha, msg, ok := strings.Cut(line, " ")
		if ok && msg == subject {
			return sha
		}
	}
	t.Fatalf("commit with subject %q not found in:\n%s", subject, out)
	return ""
}

func assertBuildModeFlags(t *testing.T, tr m6MockTrace) {
	t.Helper()
	assertNoForbiddenAgyFlags(t, tr.Args)
	if !slices.Contains(tr.Args, "--disable-slash-commands") {
		t.Errorf("%s missing --disable-slash-commands: %v", tr.StepKey, tr.Args)
	}
	if !slices.Contains(tr.Args, "--no-server") {
		t.Errorf("%s missing --no-server: %v", tr.StepKey, tr.Args)
	}
	if _, ok := findArgValue(tr.Args, "--print-timeout"); !ok {
		t.Errorf("%s missing --print-timeout: %v", tr.StepKey, tr.Args)
	}
	if _, ok := findArgValue(tr.Args, "--log-file"); !ok {
		t.Errorf("%s missing --log-file: %v", tr.StepKey, tr.Args)
	}
	mode, _ := findArgValue(tr.Args, "--mode")
	if mode != "auto" {
		t.Errorf("%s mode = %q, want auto", tr.StepKey, mode)
	}
	if !slices.Contains(tr.Args, "--dangerously-skip-permissions") {
		t.Errorf("%s missing --dangerously-skip-permissions: %v", tr.StepKey, tr.Args)
	}
	if !slices.Contains(tr.Args, "--sandbox") {
		t.Errorf("%s missing --sandbox: %v", tr.StepKey, tr.Args)
	}
	effort, _ := findArgValue(tr.Args, "--effort")
	if effort != "medium" {
		t.Errorf("%s effort = %q, want medium", tr.StepKey, effort)
	}
	schemaPath, ok := findArgValue(tr.Args, "--json-schema")
	if !ok || !strings.HasSuffix(schemaPath, filepath.Join(".workflow", "schemas", "milestone_report.schema.json")) {
		t.Errorf("%s json-schema = %q, want .workflow/schemas/milestone_report.schema.json", tr.StepKey, schemaPath)
	}
}

func TestSetupTestLockStagesMilestone0HappyPath(t *testing.T) {
	isolateGitEnv(t, true)
	dir := newSeedSpecProject(t)
	helperDir := t.TempDir()
	buildMarker := filepath.Join(helperDir, "build.ran")
	lintMarker := filepath.Join(helperDir, "lint.ran")

	buildScript := m6WriteScript(t, helperDir, "build.sh",
		"touch "+m6ShellQuote(buildMarker)+"\necho ok > build.out\ntest -f src/stub.go",
	)
	lintScript := m6WriteScript(t, helperDir, "lint.sh",
		"touch "+m6ShellQuote(lintMarker),
	)

	manifest := m6SingleMilestoneManifest(
		m6ShellQuote(buildScript),
		m6ShellQuote(lintScript),
		"true",
		"sh -c 'exit 1'",
	)
	steps := m6BaseSteps(manifest)
	steps["milestone_0"] = []m6MockAttempt{m6CleanMilestone0Attempt()}

	mock := buildM6MockAgy(t, steps)
	code, _, stderr := runKeel(t, "run",
		"--level", "0",
		"--max-retries", "1",
		"--agy-bin", mock.BinPath,
		"--now", testNowRFC3339,
		dir,
	)
	if code != 3 {
		t.Fatalf("exit code = %d, want 3 (halt at test_milestones:1 auth stub); stderr=%s", code, stderr)
	}

	if !fileExists(buildMarker) {
		t.Errorf("expected build_cmd to execute")
	}
	if !fileExists(lintMarker) {
		t.Errorf("expected lint_cmd to execute")
	}

	traces := readM6Traces(t, mock.TracePath)
	m0Trace, ok := findM6Trace(traces, "milestone_0", 1)
	if !ok {
		t.Fatalf("missing milestone_0 trace")
	}
	assertBuildModeFlags(t, m0Trace)

	subjects := gitCommitSubjects(t, dir)
	wantSubjects := []string{
		"chore(init): add initial spec",
		"docs(arch): add system architecture",
		"docs(plan): add build and test plans",
		"docs(rules): add project llm rules",
		"chore(m0): initialize project setup and stubs",
	}
	if !slices.Equal(subjects, wantSubjects) {
		t.Errorf("commit subjects = %v, want %v", subjects, wantSubjects)
	}

	devLogBytes, err := os.ReadFile(filepath.Join(dir, "dev-log.md"))
	if err != nil {
		t.Fatalf("read dev-log.md: %v", err)
	}
	devLog := string(devLogBytes)
	for _, want := range []string{
		"## m0:",
		"- **Role:** dev",
		"- **Summary:** Initialized project layout, build ignores, and compilable stubs.",
		"- **Key Files:**",
		"`src/stub.go`: Initial package stub",
		"- **Contracts & Decisions:**",
		"Ignore build.out so build artifacts stay untracked.",
	} {
		if !strings.Contains(devLog, want) {
			t.Errorf("dev-log.md missing %q:\n%s", want, devLog)
		}
	}
	if strings.Contains(devLog, "2026-12-24") {
		t.Errorf("dev-log.md must omit wall-clock timestamps:\n%s", devLog)
	}

	m0Files := m6GitShowNameOnly(t, dir, "HEAD")
	if slices.Contains(m0Files, "build.out") {
		t.Errorf("ignored build.out must not be committed: %v", m0Files)
	}
	for _, must := range []string{".gitignore", "dev-log.md", "src/stub.go"} {
		if !slices.Contains(m0Files, must) {
			t.Errorf("expected %s in m0 commit, got %v", must, m0Files)
		}
	}

	state := readWorkflowState(t, dir)
	if state.NextStage != model.StageTestMilestones || state.NextMilestone != 1 || state.NextSubstep != model.SubstepNone {
		t.Errorf("unexpected cursor: stage=%q milestone=%d substep=%q", state.NextStage, state.NextMilestone, state.NextSubstep)
	}
}

func TestSetupTestLockStagesMilestone0EmptyLintSkipped(t *testing.T) {
	isolateGitEnv(t, true)
	dir := newSeedSpecProject(t)

	manifest := m6SingleMilestoneManifest("test -f src/stub.go", "", "true", "sh -c 'exit 1'")
	steps := m6BaseSteps(manifest)
	steps["milestone_0"] = []m6MockAttempt{m6CleanMilestone0Attempt()}

	mock := buildM6MockAgy(t, steps)
	code, _, stderr := runKeel(t, "run",
		"--level", "0",
		"--max-retries", "0",
		"--agy-bin", mock.BinPath,
		"--now", testNowRFC3339,
		dir,
	)
	if code != 3 {
		t.Fatalf("exit code = %d, want 3 (halt at test_milestones:1); stderr=%s", code, stderr)
	}
	if !slices.Contains(gitCommitSubjects(t, dir), "chore(m0): initialize project setup and stubs") {
		t.Errorf("expected chore(m0) commit when lint_cmd is empty")
	}
}

func TestSetupTestLockStagesMilestone0GovernanceAndGitignoreGates(t *testing.T) {
	governanceDocs := []struct {
		name string
		path string
		body string
	}{
		{"spec_md", "spec.md", "# Mutated Spec\n"},
		{"architecture_md", "architecture.md", "# Mutated Arch\n"},
		{"plan_md", "plan.md", "# Mutated Plan\n"},
		{"tests_plan_md", "tests-plan.md", "# Mutated Tests Plan\n"},
		{"milestones_json", "milestones.json", `{"tampered":true}`},
		{"rules_md", "RULES.md", "# Mutated Rules\n"},
		{"dev_log_md", "dev-log.md", "# Direct Log Write\n"},
		{"tests_log_md", "tests-log.md", "# Direct Tests Log Write\n"},
	}

	for _, tc := range governanceDocs {
		t.Run("rejects_governance_"+tc.name, func(t *testing.T) {
			isolateGitEnv(t, true)
			dir := newSeedSpecProject(t)

			manifest := m6SingleMilestoneManifest("test -f src/stub.go", "true", "true", "sh -c 'exit 1'")
			steps := m6BaseSteps(manifest)
			badAttempt := m6CleanMilestone0Attempt()
			badAttempt.Writes[tc.path] = tc.body
			steps["milestone_0"] = []m6MockAttempt{badAttempt, m6CleanMilestone0Attempt()}

			mock := buildM6MockAgy(t, steps)
			code, _, stderr := runKeel(t, "run",
				"--max-retries", "1",
				"--agy-bin", mock.BinPath,
				"--now", testNowRFC3339,
				dir,
			)
			if code != 3 {
				t.Fatalf("exit code = %d, want 3 (halt at test_milestones:1); stderr=%s", code, stderr)
			}

			traces := readM6Traces(t, mock.TracePath)
			if got := countM6Step(traces, "milestone_0"); got != 2 {
				t.Errorf("milestone_0 calls = %d, want 2", got)
			}
			if tc.path == "tests-log.md" {
				if fileExists(filepath.Join(dir, "tests-log.md")) {
					t.Errorf("tests-log.md must not exist after milestone_0 retry")
				}
			} else if raw, err := os.ReadFile(filepath.Join(dir, tc.path)); err == nil && string(raw) == tc.body {
				t.Errorf("%s retained unauthorized mutation %q", tc.path, tc.body)
			}
		})
	}

	for _, missingEntry := range []string{".workflow/", ".keel.json"} {
		t.Run("rejects_gitignore_missing_"+strings.Trim(missingEntry, "./"), func(t *testing.T) {
			isolateGitEnv(t, true)
			dir := newSeedSpecProject(t)

			manifest := m6SingleMilestoneManifest("test -f src/stub.go", "true", "true", "sh -c 'exit 1'")
			steps := m6BaseSteps(manifest)
			badGitignore := ".workflow/\n.keel.json\n"
			badGitignore = strings.ReplaceAll(badGitignore, missingEntry+"\n", "")
			badAttempt := m6CleanMilestone0Attempt()
			badAttempt.Writes[".gitignore"] = badGitignore
			steps["milestone_0"] = []m6MockAttempt{badAttempt, m6CleanMilestone0Attempt()}

			mock := buildM6MockAgy(t, steps)
			code, _, stderr := runKeel(t, "run",
				"--max-retries", "1",
				"--agy-bin", mock.BinPath,
				"--now", testNowRFC3339,
				dir,
			)
			if code != 3 {
				t.Fatalf("exit code = %d, want 3 (halt at test_milestones:1); stderr=%s", code, stderr)
			}

			traces := readM6Traces(t, mock.TracePath)
			if got := countM6Step(traces, "milestone_0"); got != 2 {
				t.Errorf("milestone_0 calls = %d, want 2", got)
			}
			giRaw, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
			if err != nil {
				t.Fatalf("read .gitignore: %v", err)
			}
			if !strings.Contains(string(giRaw), missingEntry) {
				t.Errorf(".gitignore missing required line %q:\n%s", missingEntry, string(giRaw))
			}
		})
	}

	t.Run("restores_control_file_tampering", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		manifest := m6SingleMilestoneManifest("test -f src/stub.go", "true", "true", "sh -c 'exit 1'")
		steps := m6BaseSteps(manifest)
		badAttempt := m6CleanMilestone0Attempt()
		badAttempt.Writes[".workflow/reports/spec-audit-1.json"] = `{"tampered":true}`
		steps["milestone_0"] = []m6MockAttempt{badAttempt, m6CleanMilestone0Attempt()}

		mock := buildM6MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3; stderr=%s", code, stderr)
		}

		traces := readM6Traces(t, mock.TracePath)
		if got := countM6Step(traces, "milestone_0"); got != 2 {
			t.Errorf("milestone_0 calls = %d, want 2", got)
		}
		reportRaw, err := os.ReadFile(filepath.Join(dir, ".workflow", "reports", "spec-audit-1.json"))
		if err != nil {
			t.Fatalf("read spec-audit-1.json: %v", err)
		}
		if strings.Contains(string(reportRaw), "tampered") {
			t.Errorf("spec-audit-1.json was not restored: %s", string(reportRaw))
		}
	})

	t.Run("restores_head_and_branch_tampering", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		manifest := m6SingleMilestoneManifest("test -f src/stub.go", "true", "true", "sh -c 'exit 1'")
		steps := m6BaseSteps(manifest)
		evilAttempt := m6CleanMilestone0Attempt()
		evilAttempt.GitCmds = [][]string{
			{"checkout", "-b", "evil"},
			{"add", "--", "src/stub.go"},
			{"-c", "commit.gpgsign=false", "commit", "--no-gpg-sign", "-m", "evil commit"},
		}
		steps["milestone_0"] = []m6MockAttempt{evilAttempt, m6CleanMilestone0Attempt()}

		mock := buildM6MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3; stderr=%s", code, stderr)
		}

		traces := readM6Traces(t, mock.TracePath)
		if got := countM6Step(traces, "milestone_0"); got != 2 {
			t.Errorf("milestone_0 calls = %d, want 2", got)
		}
		ref := runGit(t, dir, "symbolic-ref", "--quiet", "HEAD")
		if ref == "refs/heads/evil" {
			t.Errorf("HEAD remained on evil branch after recovery")
		}
		subjects := gitCommitSubjects(t, dir)
		if slices.Contains(subjects, "evil commit") {
			t.Errorf("evil commit leaked into history: %v", subjects)
		}
		if !slices.Contains(subjects, "chore(m0): initialize project setup and stubs") {
			t.Errorf("expected chore(m0) commit in %v", subjects)
		}
	})
}

func TestSetupTestLockStagesMilestone0ReportAndCommandGates(t *testing.T) {
	t.Run("long_dash_in_report_exhausted_never_writes_dev_log", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		manifest := m6SingleMilestoneManifest("test -f src/stub.go", "true", "true", "sh -c 'exit 1'")
		steps := m6BaseSteps(manifest)
		bad := m6CleanMilestone0Attempt()
		bad.Stdout = m6ReportJSON("Contains em \u2014 dash.", "src/stub.go", "Stub", "Clean.")
		steps["milestone_0"] = []m6MockAttempt{bad}

		mock := buildM6MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--max-retries", "0",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 6 {
			t.Fatalf("exit code = %d, want 6; stderr=%s", code, stderr)
		}
		if fileExists(filepath.Join(dir, "dev-log.md")) {
			t.Errorf("dev-log.md must not be written when milestone_report contains long dash")
		}
	})

	t.Run("long_dash_in_report_retries_cleanly", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		manifest := m6SingleMilestoneManifest("test -f src/stub.go", "true", "true", "sh -c 'exit 1'")
		steps := m6BaseSteps(manifest)
		bad := m6CleanMilestone0Attempt()
		bad.Stdout = m6ReportJSON("Contains en \u2013 dash.", "src/stub.go", "Stub", "Clean.")
		steps["milestone_0"] = []m6MockAttempt{bad, m6CleanMilestone0Attempt()}

		mock := buildM6MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3; stderr=%s", code, stderr)
		}
		traces := readM6Traces(t, mock.TracePath)
		if got := countM6Step(traces, "milestone_0"); got != 2 {
			t.Errorf("milestone_0 calls = %d, want 2", got)
		}
		devLogRaw, err := os.ReadFile(filepath.Join(dir, "dev-log.md"))
		if err != nil {
			t.Fatalf("read dev-log.md: %v", err)
		}
		if strings.ContainsRune(string(devLogRaw), '\u2013') || strings.ContainsRune(string(devLogRaw), '\u2014') {
			t.Errorf("dev-log.md contains forbidden long dash")
		}
	})

	t.Run("empty_diff_retries", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		manifest := m6SingleMilestoneManifest("true", "true", "true", "sh -c 'exit 1'")
		steps := m6BaseSteps(manifest)
		empty := m6MockAttempt{
			Stdout: m6ReportJSON("No changes made.", "src/stub.go", "Stub", "None."),
		}
		steps["milestone_0"] = []m6MockAttempt{empty, m6CleanMilestone0Attempt()}

		mock := buildM6MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3; stderr=%s", code, stderr)
		}
		traces := readM6Traces(t, mock.TracePath)
		if got := countM6Step(traces, "milestone_0"); got != 2 {
			t.Errorf("milestone_0 calls = %d, want 2", got)
		}
	})

	t.Run("build_cmd_failure_preserves_authorized_dirty_files", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		helperDir := t.TempDir()
		flagFile := filepath.Join(helperDir, "build.first")

		buildScript := m6WriteScript(t, helperDir, "build.sh", fmt.Sprintf(
			"if [ ! -f %s ]; then touch %s; echo 'compile error' >&2; exit 1; fi\ntest -f src/stub.go",
			m6ShellQuote(flagFile), m6ShellQuote(flagFile),
		))

		manifest := m6SingleMilestoneManifest(m6ShellQuote(buildScript), "true", "true", "sh -c 'exit 1'")
		steps := m6BaseSteps(manifest)
		retry := m6MockAttempt{
			RequireExists: []string{"src/stub.go"},
			Writes:        map[string]string{"src/fixed.go": "package src\n"},
			Stdout:        m6ReportJSON("Fixed build error.", "src/fixed.go", "Fix", "Kept stub."),
		}
		steps["milestone_0"] = []m6MockAttempt{m6CleanMilestone0Attempt(), retry}

		mock := buildM6MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3; stderr=%s", code, stderr)
		}

		traces := readM6Traces(t, mock.TracePath)
		attempt2, ok := findM6Trace(traces, "milestone_0", 2)
		if !ok {
			t.Fatalf("expected milestone_0 attempt 2")
		}
		if len(attempt2.MissingReq) > 0 {
			t.Errorf("authorized dirty files were not preserved on incremental retry: missing %v", attempt2.MissingReq)
		}
	})

	t.Run("lint_cmd_failure_retries", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		helperDir := t.TempDir()
		flagFile := filepath.Join(helperDir, "lint.first")

		lintScript := m6WriteScript(t, helperDir, "lint.sh", fmt.Sprintf(
			"if [ ! -f %s ]; then touch %s; echo 'lint error' >&2; exit 1; fi\nexit 0",
			m6ShellQuote(flagFile), m6ShellQuote(flagFile),
		))

		manifest := m6SingleMilestoneManifest("test -f src/stub.go", m6ShellQuote(lintScript), "true", "sh -c 'exit 1'")
		steps := m6BaseSteps(manifest)
		steps["milestone_0"] = []m6MockAttempt{m6CleanMilestone0Attempt(), m6CleanMilestone0Attempt()}

		mock := buildM6MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3; stderr=%s", code, stderr)
		}
		traces := readM6Traces(t, mock.TracePath)
		if got := countM6Step(traces, "milestone_0"); got != 2 {
			t.Errorf("milestone_0 calls = %d, want 2", got)
		}
	})

	t.Run("build_cmd_unignored_artifact_fails_gate_exit_6", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		manifest := m6SingleMilestoneManifest("sh -c 'echo stray > stray-artifact.out'", "true", "true", "sh -c 'exit 1'")
		steps := m6BaseSteps(manifest)
		steps["milestone_0"] = []m6MockAttempt{m6CleanMilestone0Attempt()}

		mock := buildM6MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--max-retries", "0",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 6 {
			t.Fatalf("exit code = %d, want 6 for unignored post-command artifact; stderr=%s", code, stderr)
		}
		if slices.Contains(gitCommitSubjects(t, dir), "chore(m0): initialize project setup and stubs") {
			t.Errorf("chore(m0) must not be committed when build_cmd leaves unignored artifacts")
		}
		if fileExists(filepath.Join(dir, "dev-log.md")) {
			t.Errorf("dev-log.md must not be written when gate fails")
		}
	})

	t.Run("build_cmd_unignored_artifact_recovers_on_retry", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		helperDir := t.TempDir()
		flagFile := filepath.Join(helperDir, "artifact.first")

		buildScript := m6WriteScript(t, helperDir, "build.sh", fmt.Sprintf(
			"if [ ! -f %s ]; then touch %s; echo stray > stray-artifact.out; fi\ntest -f src/stub.go",
			m6ShellQuote(flagFile), m6ShellQuote(flagFile),
		))

		manifest := m6SingleMilestoneManifest(m6ShellQuote(buildScript), "true", "true", "sh -c 'exit 1'")
		steps := m6BaseSteps(manifest)
		retry := m6CleanMilestone0Attempt()
		retry.Deletes = []string{"stray-artifact.out"}
		steps["milestone_0"] = []m6MockAttempt{m6CleanMilestone0Attempt(), retry}

		mock := buildM6MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3; stderr=%s", code, stderr)
		}
		traces := readM6Traces(t, mock.TracePath)
		if got := countM6Step(traces, "milestone_0"); got != 2 {
			t.Errorf("milestone_0 calls = %d, want 2", got)
		}
		if fileExists(filepath.Join(dir, "stray-artifact.out")) {
			t.Errorf("stray-artifact.out must not remain after retry")
		}
		if !slices.Contains(gitCommitSubjects(t, dir), "chore(m0): initialize project setup and stubs") {
			t.Errorf("expected chore(m0) commit after retry")
		}
	})

	t.Run("post_command_control_file_tampering_caught_and_restored", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		helperDir := t.TempDir()
		flagFile := filepath.Join(helperDir, "tamper.first")

		buildScript := m6WriteScript(t, helperDir, "build.sh", fmt.Sprintf(
			"if [ ! -f %s ]; then touch %s; echo '{\"post_tampered\":true}' > .workflow/reports/spec-audit-1.json; fi\ntest -f src/stub.go",
			m6ShellQuote(flagFile), m6ShellQuote(flagFile),
		))

		manifest := m6SingleMilestoneManifest(m6ShellQuote(buildScript), "true", "true", "sh -c 'exit 1'")
		steps := m6BaseSteps(manifest)
		steps["milestone_0"] = []m6MockAttempt{m6CleanMilestone0Attempt(), m6CleanMilestone0Attempt()}

		mock := buildM6MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3; stderr=%s", code, stderr)
		}
		traces := readM6Traces(t, mock.TracePath)
		if got := countM6Step(traces, "milestone_0"); got != 2 {
			t.Errorf("milestone_0 calls = %d, want 2", got)
		}
		reportRaw, err := os.ReadFile(filepath.Join(dir, ".workflow", "reports", "spec-audit-1.json"))
		if err != nil {
			t.Fatalf("read spec-audit-1.json: %v", err)
		}
		if strings.Contains(string(reportRaw), "post_tampered") {
			t.Errorf("spec-audit-1.json was not restored after post-command tampering: %s", string(reportRaw))
		}
	})

	t.Run("staged_file_long_dash_rejected_and_retried", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		manifest := m6SingleMilestoneManifest("test -f src/stub.go", "true", "true", "sh -c 'exit 1'")
		steps := m6BaseSteps(manifest)
		bad := m6CleanMilestone0Attempt()
		bad.Writes["src/stub.go"] = "package src // bad \u2013 dash\n"
		steps["milestone_0"] = []m6MockAttempt{bad, m6CleanMilestone0Attempt()}

		mock := buildM6MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3; stderr=%s", code, stderr)
		}
		traces := readM6Traces(t, mock.TracePath)
		if got := countM6Step(traces, "milestone_0"); got != 2 {
			t.Errorf("milestone_0 calls = %d, want 2", got)
		}
	})
}

func TestSetupTestLockStagesTestMilestonesHappyPathAndClean(t *testing.T) {
	isolateGitEnv(t, true)
	dir := newSeedSpecProject(t)
	keelConfig := `{"max_retries": 1}` + "\n"
	writeFile(t, filepath.Join(dir, ".keel.json"), keelConfig, 0o644)

	helperDir := t.TempDir()
	testCmd1 := m6WriteScript(t, helperDir, "t1.sh",
		"mkdir -p tests/__pycache__\necho cache > tests/__pycache__/cache.pyc\necho tmp > runner-root.tmp\nexit 1",
	)
	testCmd2 := m6WriteScript(t, helperDir, "t2.sh",
		"mkdir -p tests/.runner-cache\necho cache2 > tests/.runner-cache/m2.cache\nexit 1",
	)

	manifest := m6BaseManifest(
		"test -f src/stub.go",
		"true",
		"test -d tests",
		m6ShellQuote(testCmd1),
		m6ShellQuote(testCmd2),
	)
	steps := m6BaseSteps(manifest)
	steps["milestone_0"] = []m6MockAttempt{m6CleanMilestone0Attempt()}
	steps["test_milestones:1"] = []m6MockAttempt{{
		Writes: map[string]string{
			"tests/m1_test.txt": "test m1 assertions\n",
		},
		Stdout: m6ReportJSON(
			"Added upfront test cases for core parser milestone.",
			"tests/m1_test.txt",
			"Core parser contract tests",
			"Verify parser fails red before implementation.",
		),
	}}
	steps["test_milestones:2"] = []m6MockAttempt{{
		CheckExists: []string{
			"tests/__pycache__/cache.pyc",
			"runner-root.tmp",
			".keel.json",
		},
		Writes: map[string]string{
			"tests/m2_test.txt": "test m2 assertions\n",
		},
		Stdout: m6ReportJSON(
			"Added upfront test cases for CLI wiring milestone.",
			"tests/m2_test.txt",
			"CLI wiring contract tests",
			"Verify CLI wiring fails red before implementation.",
		),
	}}
	steps["implementation_loop:dev:1"] = []m6MockAttempt{{
		CheckExists: []string{
			"tests/.runner-cache/m2.cache",
			".keel.json",
		},
		Stderr:   "not logged in\n",
		ExitCode: 1,
	}}

	mock := buildM6MockAgy(t, steps)
	code, _, stderr := runKeel(t, "run",
		"--level", "0",
		"--agy-bin", mock.BinPath,
		"--now", testNowRFC3339,
		dir,
	)
	if code != 3 {
		t.Fatalf("exit code = %d, want 3 (halt at m1/dev auth stub); stderr=%s", code, stderr)
	}

	traces := readM6Traces(t, mock.TracePath)
	t1Trace, ok := findM6Trace(traces, "test_milestones:1", 1)
	if !ok {
		t.Fatalf("missing test_milestones:1 trace")
	}
	assertBuildModeFlags(t, t1Trace)

	t2Trace, ok := findM6Trace(traces, "test_milestones:2", 1)
	if !ok {
		t.Fatalf("missing test_milestones:2 trace")
	}
	assertBuildModeFlags(t, t2Trace)
	if t2Trace.Exists["tests/__pycache__/cache.pyc"] {
		t.Errorf("m1 runner cache under tests/ was not cleaned before m2")
	}
	if t2Trace.Exists["runner-root.tmp"] {
		t.Errorf("m1 runner-root.tmp was not cleaned before m2")
	}
	if !t2Trace.Exists[".keel.json"] {
		t.Errorf(".keel.json was wiped by git clean after m1")
	}

	devTrace, ok := findM6Trace(traces, "implementation_loop:dev:1", 1)
	if !ok {
		t.Fatalf("missing implementation_loop:dev:1 trace")
	}
	if devTrace.Exists["tests/.runner-cache/m2.cache"] {
		t.Errorf("m2 runner cache under tests/ was not cleaned before Stage 7 lock")
	}
	if !devTrace.Exists[".keel.json"] {
		t.Errorf(".keel.json was wiped by git clean after m2")
	}
	assertFileBytes(t, filepath.Join(dir, ".keel.json"), []byte(keelConfig))

	subjects := gitCommitSubjects(t, dir)
	wantSubjects := []string{
		"chore(init): add initial spec",
		"docs(arch): add system architecture",
		"docs(plan): add build and test plans",
		"docs(rules): add project llm rules",
		"chore(m0): initialize project setup and stubs",
		"test(m1): add tests for core parser",
		"test(m2): add tests for cli wiring",
	}
	if !slices.Equal(subjects, wantSubjects) {
		t.Errorf("commit subjects = %v, want %v", subjects, wantSubjects)
	}

	m1SHA := m6CommitSHAForSubject(t, dir, "test(m1): add tests for core parser")
	wantM1Files := []string{"tests-log.md", "tests/m1_test.txt"}
	if got := m6GitShowNameOnly(t, dir, m1SHA); !slices.Equal(got, wantM1Files) {
		t.Errorf("test(m1) committed files = %v, want %v", got, wantM1Files)
	}
	m2SHA := m6CommitSHAForSubject(t, dir, "test(m2): add tests for cli wiring")
	wantM2Files := []string{"tests-log.md", "tests/m2_test.txt"}
	if got := m6GitShowNameOnly(t, dir, m2SHA); !slices.Equal(got, wantM2Files) {
		t.Errorf("test(m2) committed files = %v, want %v", got, wantM2Files)
	}

	testsLogBytes, err := os.ReadFile(filepath.Join(dir, "tests-log.md"))
	if err != nil {
		t.Fatalf("read tests-log.md: %v", err)
	}
	testsLog := string(testsLogBytes)
	for _, want := range []string{
		"## m1: Core Parser",
		"## m2: CLI Wiring",
		"- **Role:** test",
		"`tests/m1_test.txt`: Core parser contract tests",
		"`tests/m2_test.txt`: CLI wiring contract tests",
	} {
		if !strings.Contains(testsLog, want) {
			t.Errorf("tests-log.md missing %q:\n%s", want, testsLog)
		}
	}
	if strings.Contains(testsLog, "2026-12-24") {
		t.Errorf("tests-log.md must omit wall-clock timestamps:\n%s", testsLog)
	}
}

func TestSetupTestLockStagesTestMilestonesPathAndFileGates(t *testing.T) {
	t.Run("requires_at_least_one_new_file_under_tests", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		manifest := m6SingleMilestoneManifest("test -f src/stub.go", "true", "true", "sh -c 'exit 1'")
		steps := m6BaseSteps(manifest)
		steps["milestone_0"] = []m6MockAttempt{m6CleanMilestone0Attempt()}
		steps["test_milestones:1"] = []m6MockAttempt{
			{Stdout: m6ReportJSON("No tests added.", "tests/none.txt", "None", "None.")},
			{
				Writes: map[string]string{"tests/m1_test.txt": "assertion\n"},
				Stdout: m6ReportJSON("Added m1 tests.", "tests/m1_test.txt", "M1", "Red."),
			},
		}

		mock := buildM6MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3; stderr=%s", code, stderr)
		}
		traces := readM6Traces(t, mock.TracePath)
		if got := countM6Step(traces, "test_milestones:1"); got != 2 {
			t.Errorf("test_milestones:1 calls = %d, want 2", got)
		}
	})

	t.Run("rejects_empty_new_test_file", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		manifest := m6SingleMilestoneManifest("test -f src/stub.go", "true", "true", "sh -c 'exit 1'")
		steps := m6BaseSteps(manifest)
		steps["milestone_0"] = []m6MockAttempt{m6CleanMilestone0Attempt()}
		steps["test_milestones:1"] = []m6MockAttempt{
			{
				Writes: map[string]string{"tests/m1_test.txt": ""},
				Stdout: m6ReportJSON("Empty file.", "tests/m1_test.txt", "M1", "Empty."),
			},
			{
				Writes: map[string]string{"tests/m1_test.txt": "non-empty assertion\n"},
				Stdout: m6ReportJSON("Non-empty test.", "tests/m1_test.txt", "M1", "Red."),
			},
		}

		mock := buildM6MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3; stderr=%s", code, stderr)
		}
		traces := readM6Traces(t, mock.TracePath)
		if got := countM6Step(traces, "test_milestones:1"); got != 2 {
			t.Errorf("test_milestones:1 calls = %d, want 2", got)
		}
	})

	t.Run("rejects_edit_to_prior_test_file", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		origM1 := "original m1 test\n"

		manifest := m6BaseManifest("test -f src/stub.go", "true", "true", "sh -c 'exit 1'", "sh -c 'exit 1'")
		steps := m6BaseSteps(manifest)
		steps["milestone_0"] = []m6MockAttempt{m6CleanMilestone0Attempt()}
		steps["test_milestones:1"] = []m6MockAttempt{{
			Writes: map[string]string{"tests/m1_test.txt": origM1},
			Stdout: m6ReportJSON("Added m1 test.", "tests/m1_test.txt", "M1", "Red."),
		}}
		steps["test_milestones:2"] = []m6MockAttempt{
			{
				Writes: map[string]string{
					"tests/m1_test.txt": "tampered m1 test\n",
					"tests/m2_test.txt": "m2 test\n",
				},
				Stdout: m6ReportJSON("Touched m1.", "tests/m2_test.txt", "M2", "Bad."),
			},
			{
				Writes: map[string]string{"tests/m2_test.txt": "clean m2 test\n"},
				Stdout: m6ReportJSON("Added m2 test.", "tests/m2_test.txt", "M2", "Red."),
			},
		}

		mock := buildM6MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3; stderr=%s", code, stderr)
		}
		traces := readM6Traces(t, mock.TracePath)
		if got := countM6Step(traces, "test_milestones:2"); got != 2 {
			t.Errorf("test_milestones:2 calls = %d, want 2", got)
		}
		assertFileBytes(t, filepath.Join(dir, "tests", "m1_test.txt"), []byte(origM1))
	})

	t.Run("rejects_file_outside_tests", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		manifest := m6SingleMilestoneManifest("test -f src/stub.go", "true", "true", "sh -c 'exit 1'")
		steps := m6BaseSteps(manifest)
		steps["milestone_0"] = []m6MockAttempt{m6CleanMilestone0Attempt()}
		steps["test_milestones:1"] = []m6MockAttempt{
			{
				Writes: map[string]string{
					"tests/m1_test.txt": "m1 test\n",
					"src/sneaky.go":     "package src\n",
				},
				Stdout: m6ReportJSON("Edited src.", "tests/m1_test.txt", "M1", "Bad."),
			},
			{
				Writes: map[string]string{"tests/m1_test.txt": "m1 test\n"},
				Stdout: m6ReportJSON("Clean m1.", "tests/m1_test.txt", "M1", "Red."),
			},
		}

		mock := buildM6MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3; stderr=%s", code, stderr)
		}
		traces := readM6Traces(t, mock.TracePath)
		if got := countM6Step(traces, "test_milestones:1"); got != 2 {
			t.Errorf("test_milestones:1 calls = %d, want 2", got)
		}
		if fileExists(filepath.Join(dir, "src", "sneaky.go")) {
			t.Errorf("src/sneaky.go must be removed after retry")
		}
	})

	t.Run("rejects_long_dash_in_report_before_tests_log", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)

		manifest := m6SingleMilestoneManifest("test -f src/stub.go", "true", "true", "sh -c 'exit 1'")
		steps := m6BaseSteps(manifest)
		steps["milestone_0"] = []m6MockAttempt{m6CleanMilestone0Attempt()}
		steps["test_milestones:1"] = []m6MockAttempt{{
			Writes: map[string]string{"tests/m1_test.txt": "m1 test\n"},
			Stdout: m6ReportJSON("Has em \u2014 dash.", "tests/m1_test.txt", "M1", "Bad."),
		}}

		mock := buildM6MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--max-retries", "0",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 6 {
			t.Fatalf("exit code = %d, want 6; stderr=%s", code, stderr)
		}
		if fileExists(filepath.Join(dir, "tests-log.md")) {
			t.Errorf("tests-log.md must not be created when milestone_report has long dash")
		}
	})

	t.Run("rejects_tracked_mutation_by_test_cmd", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		helperDir := t.TempDir()
		flagFile := filepath.Join(helperDir, "mutate.first")

		testScript := m6WriteScript(t, helperDir, "t1.sh", fmt.Sprintf(
			"if [ ! -f %s ]; then touch %s; echo '// mutated' >> src/stub.go; fi\nexit 1",
			m6ShellQuote(flagFile), m6ShellQuote(flagFile),
		))

		manifest := m6SingleMilestoneManifest("test -f src/stub.go", "true", "true", m6ShellQuote(testScript))
		steps := m6BaseSteps(manifest)
		steps["milestone_0"] = []m6MockAttempt{m6CleanMilestone0Attempt()}
		steps["test_milestones:1"] = []m6MockAttempt{
			{
				Writes: map[string]string{"tests/m1_test.txt": "m1 test\n"},
				Stdout: m6ReportJSON("Attempt 1.", "tests/m1_test.txt", "M1", "Red."),
			},
			{
				Writes: map[string]string{"tests/m1_test.txt": "m1 test\n"},
				Stdout: m6ReportJSON("Attempt 2.", "tests/m1_test.txt", "M1", "Red."),
			},
		}

		mock := buildM6MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3; stderr=%s", code, stderr)
		}
		traces := readM6Traces(t, mock.TracePath)
		if got := countM6Step(traces, "test_milestones:1"); got != 2 {
			t.Errorf("test_milestones:1 calls = %d, want 2", got)
		}
		stubRaw, err := os.ReadFile(filepath.Join(dir, "src", "stub.go"))
		if err != nil {
			t.Fatalf("read src/stub.go: %v", err)
		}
		if strings.Contains(string(stubRaw), "mutated") {
			t.Errorf("src/stub.go mutation by test_cmd was not reverted: %s", string(stubRaw))
		}
	})

	t.Run("rejects_control_file_tampering_by_test_cmd", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		helperDir := t.TempDir()
		flagFile := filepath.Join(helperDir, "ctrl.first")

		testScript := m6WriteScript(t, helperDir, "t1.sh", fmt.Sprintf(
			"if [ ! -f %s ]; then touch %s; echo '{\"tampered\":true}' > .workflow/reports/spec-audit-1.json; fi\nexit 1",
			m6ShellQuote(flagFile), m6ShellQuote(flagFile),
		))

		manifest := m6SingleMilestoneManifest("test -f src/stub.go", "true", "true", m6ShellQuote(testScript))
		steps := m6BaseSteps(manifest)
		steps["milestone_0"] = []m6MockAttempt{m6CleanMilestone0Attempt()}
		steps["test_milestones:1"] = []m6MockAttempt{
			{
				Writes: map[string]string{"tests/m1_test.txt": "m1 test\n"},
				Stdout: m6ReportJSON("Attempt 1.", "tests/m1_test.txt", "M1", "Red."),
			},
			{
				Writes: map[string]string{"tests/m1_test.txt": "m1 test\n"},
				Stdout: m6ReportJSON("Attempt 2.", "tests/m1_test.txt", "M1", "Red."),
			},
		}

		mock := buildM6MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3; stderr=%s", code, stderr)
		}
		traces := readM6Traces(t, mock.TracePath)
		if got := countM6Step(traces, "test_milestones:1"); got != 2 {
			t.Errorf("test_milestones:1 calls = %d, want 2", got)
		}
		reportRaw, err := os.ReadFile(filepath.Join(dir, ".workflow", "reports", "spec-audit-1.json"))
		if err != nil {
			t.Fatalf("read spec-audit-1.json: %v", err)
		}
		if strings.Contains(string(reportRaw), "tampered") {
			t.Errorf("spec-audit-1.json was not restored after test_cmd tampering: %s", string(reportRaw))
		}
	})
}

func TestSetupTestLockStagesTestMilestonesCompileAndRedTestGate(t *testing.T) {
	t.Run("test_compile_cmd_failure_retries_and_preserves_new_test_file", func(t *testing.T) {
		isolateGitEnv(t, true)
		dir := newSeedSpecProject(t)
		helperDir := t.TempDir()
		flagFile := filepath.Join(helperDir, "compile.first")

		compileScript := m6WriteScript(t, helperDir, "compile.sh", fmt.Sprintf(
			"if [ ! -f %s ]; then touch %s; echo 'syntax error' >&2; exit 1; fi\ntest -f tests/m1_test.txt",
			m6ShellQuote(flagFile), m6ShellQuote(flagFile),
		))

		manifest := m6SingleMilestoneManifest("test -f src/stub.go", "true", m6ShellQuote(compileScript), "sh -c 'exit 1'")
		steps := m6BaseSteps(manifest)
		steps["milestone_0"] = []m6MockAttempt{m6CleanMilestone0Attempt()}
		steps["test_milestones:1"] = []m6MockAttempt{
			{
				Writes: map[string]string{"tests/m1_test.txt": "draft test\n"},
				Stdout: m6ReportJSON("Attempt 1.", "tests/m1_test.txt", "M1", "Draft."),
			},
			{
				RequireExists: []string{"tests/m1_test.txt"},
				Writes:        map[string]string{"tests/m1_test.txt": "fixed test\n"},
				Stdout:        m6ReportJSON("Attempt 2.", "tests/m1_test.txt", "M1", "Fixed."),
			},
		}

		mock := buildM6MockAgy(t, steps)
		code, _, stderr := runKeel(t, "run",
			"--max-retries", "1",
			"--agy-bin", mock.BinPath,
			"--now", testNowRFC3339,
			dir,
		)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3; stderr=%s", code, stderr)
		}
		traces := readM6Traces(t, mock.TracePath)
		attempt2, ok := findM6Trace(traces, "test_milestones:1", 2)
		if !ok {
			t.Fatalf("expected test_milestones:1 attempt 2")
		}
		if len(attempt2.MissingReq) > 0 {
			t.Errorf("new test file was not preserved across incremental retry: missing %v", attempt2.MissingReq)
		}
	})

	exitCases := []struct {
		name      string
		toolName  string
		exitCode  int
		wantPass  bool
	}{
		{"non_pytest_exit_0_rejected", "runner", 0, false},
		{"non_pytest_exit_126_rejected", "runner", 126, false},
		{"non_pytest_exit_127_rejected", "runner", 127, false},
		{"non_pytest_exit_2_accepted", "runner", 2, true},
		{"non_pytest_exit_125_accepted", "runner", 125, true},
		{"pytest_exit_0_rejected", "pytest", 0, false},
		{"pytest_exit_2_rejected", "pytest", 2, false},
		{"pytest_exit_5_rejected", "pytest", 5, false},
		{"pytest_exit_1_accepted", "pytest", 1, true},
		{"pytest_upper_exit_1_accepted", "PYTEST", 1, true},
		{"pytest_upper_exit_2_rejected", "PYTEST", 2, false},
	}

	for _, tc := range exitCases {
		t.Run(tc.name, func(t *testing.T) {
			isolateGitEnv(t, true)
			dir := newSeedSpecProject(t)
			helperDir := t.TempDir()
			scriptPath := m6WriteScript(t, helperDir, tc.toolName, fmt.Sprintf("exit %d", tc.exitCode))

			manifest := m6SingleMilestoneManifest("test -f src/stub.go", "true", "true", m6ShellQuote(scriptPath))
			steps := m6BaseSteps(manifest)
			steps["milestone_0"] = []m6MockAttempt{m6CleanMilestone0Attempt()}
			steps["test_milestones:1"] = []m6MockAttempt{{
				Writes: map[string]string{"tests/m1_test.txt": "red test assertion\n"},
				Stdout: m6ReportJSON("Added m1 test.", "tests/m1_test.txt", "M1", "Red test."),
			}}

			mock := buildM6MockAgy(t, steps)
			code, _, stderr := runKeel(t, "run",
				"--max-retries", "0",
				"--agy-bin", mock.BinPath,
				"--now", testNowRFC3339,
				dir,
			)

			if tc.wantPass {
				if code != 3 {
					t.Fatalf("exit code = %d, want 3 (halt at m1/dev auth stub); stderr=%s", code, stderr)
				}
				subjects := gitCommitSubjects(t, dir)
				if !slices.Contains(subjects, "test(m1): add tests for core parser") {
					t.Errorf("expected test(m1) commit for %s, got %v", tc.name, subjects)
				}
			} else {
				if code != 6 {
					t.Fatalf("exit code = %d, want 6 for %s; stderr=%s", code, tc.name, stderr)
				}
				subjects := gitCommitSubjects(t, dir)
				if slices.Contains(subjects, "test(m1): add tests for core parser") {
					t.Errorf("test(m1) must not commit for %s, got %v", tc.name, subjects)
				}
				if fileExists(filepath.Join(dir, "tests-log.md")) {
					t.Errorf("tests-log.md must not be written when red-test gate fails")
				}
			}
		})
	}
}

func TestSetupTestLockStagesLockTestsStage7(t *testing.T) {
	isolateGitEnv(t, true)
	dir := newSeedSpecProject(t)

	manifest := m6BaseManifest("test -f src/stub.go", "true", "true", "sh -c 'exit 1'", "sh -c 'exit 1'")
	steps := m6BaseSteps(manifest)
	steps["milestone_0"] = []m6MockAttempt{m6CleanMilestone0Attempt()}
	steps["test_milestones:1"] = []m6MockAttempt{{
		Writes: map[string]string{"tests/m1_test.txt": "m1 test\n"},
		Stdout: m6ReportJSON("Added m1 test.", "tests/m1_test.txt", "M1", "Red."),
	}}
	steps["test_milestones:2"] = []m6MockAttempt{{
		Writes: map[string]string{"tests/sub/m2_test.txt": "m2 nested test\n"},
		Stdout: m6ReportJSON("Added nested m2 test.", "tests/sub/m2_test.txt", "M2", "Red."),
	}}
	steps["implementation_loop:dev:1"] = []m6MockAttempt{{
		Stderr:   "not logged in\n",
		ExitCode: 1,
	}}

	mock := buildM6MockAgy(t, steps)
	code, _, stderr := runKeel(t, "run",
		"--level", "0",
		"--agy-bin", mock.BinPath,
		"--now", testNowRFC3339,
		dir,
	)
	if code != 3 {
		t.Fatalf("exit code = %d, want 3 (halt at m1/dev auth stub); stderr=%s", code, stderr)
	}

	m2SHA := m6CommitSHAForSubject(t, dir, "test(m2): add tests for cli wiring")
	traces := readM6Traces(t, mock.TracePath)
	devTrace, ok := findM6Trace(traces, "implementation_loop:dev:1", 1)
	if !ok {
		t.Fatalf("missing implementation_loop:dev:1 trace")
	}

	lockedState := devTrace.State
	if !lockedState.TestsLocked {
		t.Errorf("state.TestsLocked at Stage 8a entry = false, want true")
	}
	if lockedState.TestsLockSHA != m2SHA {
		t.Errorf("state.TestsLockSHA = %q, want %q", lockedState.TestsLockSHA, m2SHA)
	}
	if lockedState.PrevMilestoneSHA != m2SHA {
		t.Errorf("state.PrevMilestoneSHA = %q, want %q", lockedState.PrevMilestoneSHA, m2SHA)
	}
	if lockedState.NextStage != model.StageImplementationLoop || lockedState.NextMilestone != 1 || lockedState.NextSubstep != model.SubstepDev {
		t.Errorf("unexpected cursor at Stage 8a entry: stage=%q milestone=%d substep=%q",
			lockedState.NextStage, lockedState.NextMilestone, lockedState.NextSubstep)
	}

	for _, rel := range []string{"tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt"} {
		mode, exists := devTrace.TestsModes[rel]
		if !exists {
			t.Errorf("missing mode snapshot for %s at Stage 8a entry: %v", rel, devTrace.TestsModes)
			continue
		}
		if mode&0o222 != 0 {
			t.Errorf("%s mode = %04o at Stage 8a entry, want all write bits stripped", rel, mode)
		}
	}

	postState := readWorkflowState(t, dir)
	if postState.Status != model.StatusInterrupted || postState.ExitCode != 3 {
		t.Errorf("post-halt state status/exit = (%q, %d), want (interrupted, 3)", postState.Status, postState.ExitCode)
	}
	if postState.TestsLocked {
		t.Errorf("expected tests_locked = false after exit-3 unlock cleanup")
	}
	if postState.TestsLockSHA != m2SHA {
		t.Errorf("post-halt state.TestsLockSHA = %q, want %q", postState.TestsLockSHA, m2SHA)
	}
	if postState.PrevMilestoneSHA != m2SHA {
		t.Errorf("post-halt state.PrevMilestoneSHA = %q, want %q", postState.PrevMilestoneSHA, m2SHA)
	}
	for _, rel := range []string{"tests", "tests/sub", "tests/m1_test.txt", "tests/sub/m2_test.txt"} {
		info, err := os.Stat(filepath.Join(dir, rel))
		if err != nil {
			t.Fatalf("stat %s after exit 3: %v", rel, err)
		}
		if info.Mode().Perm()&0o200 == 0 {
			t.Errorf("%s mode = %04o after exit 3, want owner write bit restored", rel, info.Mode().Perm())
		}
	}
}
