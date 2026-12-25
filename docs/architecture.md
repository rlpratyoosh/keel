# Keel System Architecture

This document describes Keel's package structure, public API contracts, state machine, and subsystem design for human contributors, maintainers, and future LLM sessions working on the codebase.

## 1. Overview & Architectural Principles

`keel` is a single-binary Go CLI orchestrator (Go 1.23+, Linux/POSIX) that drives isolated `agy` subprocesses through a deterministic, checkpointed software development pipeline.

### Core Design Principles

* **Strict Boundary Separation:** Side effects (OS filesystem, `flock`, POSIX process groups, `git` CLI, `agy` CLI) live in thin, testable infrastructure packages under `internal/`. Business logic (state machine, gates, retry policy, resume reconciliation) depends on narrow interfaces and pure functions.

* **Deterministic & Atomic Persistence:** Every state transition writes `.workflow/state.json` via `temp + fsync + rename` before advancing. Markdown logs (`dev-log.md`, `tests-log.md`) omit wall-clock timestamps and are written solely by `keel` after all gates pass.

* **Zero-Trust Subprocess Model:** Every `agy` and shell command runs in its own POSIX process group (`Setpgid: true`) with bounded RAM capture (16 KiB tail) and full disk logging. Post-session gates verify `HEAD`, branch ref, in-memory control-file byte snapshots, dual-baseline immutability, long-dash absence, and post-command worktree cleanliness.

* **Stable Public Contracts:** The exported package paths, types, constants, and function signatures in Section 3 define the stable boundary between `internal/` packages and the test suite under `tests/`.

## 2. Repository & Package Layout

```text
<keel-repo>/
├── go.mod                        # module github.com/rlpratyoosh/keel (Go 1.23+)
├── go.sum
├── cmd/
│   └── keel/
│       └── main.go               # Thin entrypoint calling cli.Run(os.Args[1:], ...)
├── internal/
│   ├── cli/
│   │   ├── cli.go                # Subcommand dispatch: run, status, unlock
│   │   └── config.go             # Flag, env (KEEL_*), .keel.json precedence & validation
│   ├── model/
│   │   ├── config.go             # Shared Config struct (re-exported by internal/cli)
│   │   ├── state.go              # WorkflowState, Stage, Substep, Status enums
│   │   ├── schemas.go            # AuditReport, MilestonesManifest, RulesDoc, MilestoneReport
│   │   └── errors.go             # Typed ExitError mapping cleanly to exit codes 0..8, 130, 143
│   ├── fsx/
│   │   ├── atomic.go             # AtomicWriteFile (tmp + fsync + rename)
│   │   ├── lock.go               # Non-blocking flock (LOCK_EX | LOCK_NB)
│   │   └── perms.go              # LockDir (a-w) and UnlockDirTopDown (u+w dirs before files)
│   ├── execx/
│   │   ├── runner.go             # Process-group runner (Setpgid), timeout, SIGTERM->5s->SIGKILL
│   │   └── ringbuf.go            # 16 KiB bounded tail buffer + file tee writer
│   ├── gitx/
│   │   ├── git.go                # Isolated GIT_DIR/GIT_WORK_TREE wrapper
│   │   └── status.go             # git status --porcelain=v1 -z --untracked-files=all parser
│   ├── schema/
│   │   ├── embed.go              # go:embed schemas/*.json + MaterializeSchemas
│   │   ├── validator.go          # Strict JSON validation (additionalProperties: false)
│   │   └── schemas/
│   │       ├── audit_report.schema.json
│   │       ├── milestones.schema.json
│   │       ├── rules_doc.schema.json
│   │       └── milestone_report.schema.json
│   ├── prompts/
│   │   ├── embed.go              # go:embed templates/*.tmpl + --prompts-dir override loader
│   │   ├── render.go             # 32 KiB UTF-8 prompt budget & 16 KiB UTF-8 diagnostic truncation
│   │   └── templates/
│   │       ├── spec_audit.tmpl
│   │       ├── spec_fix.tmpl
│   │       ├── architecture.tmpl
│   │       ├── planning.tmpl
│   │       ├── rules.tmpl
│   │       ├── milestone_0.tmpl
│   │       ├── test_milestone.tmpl
│   │       ├── dev_milestone.tmpl
│   │       ├── level1_verify.tmpl
│   │       └── level1_fix.tmpl
│   ├── agy/
│   │   ├── client.go             # agy CLI invocation, JSON wrapper extraction, exit classification
│   │   └── classify.go           # Auth/quota indicator matching & priority exit classification
│   ├── integrity/
│   │   ├── snapshot.go           # In-memory byte snapshots of control files + diff-mK.patch SHA-256
│   │   ├── dash.go               # U+2014 / U+2013 scanner (files, strings, binary NUL-skip)
│   │   └── gates.go              # Path gates, dual-baseline immutability, .gitignore & heading parity
│   ├── logs/
│   │   └── markdown.go           # Deterministic dev-log.md, tests-log.md, and RULES.md writers
│   └── pipeline/
│       ├── preflight.go          # Read-only preflight, lock acquisition, Stage 0 init
│       ├── resume.go             # --resume reconciliation & validation
│       ├── orchestrator.go       # Main stage dispatch loop, signal handling, defer unlock
│       ├── stage_spec.go         # Stage 1: spec_loop (audit, fix, final_audit)
│       ├── stage_docs.go         # Stages 2-4: architecture, planning, rules
│       ├── stage_setup.go        # Stage 5: milestone_0
│       ├── stage_tests.go        # Stages 6-7: test_milestones, lock_tests
│       ├── stage_impl.go         # Stage 8: implementation_loop (dev, verify, fix)
│       └── stage_finalize.go     # Stage 9: finalize
└── tests/
    ├── testutil/
    │   └── harness.go            # Temp project builders, mock agy binary generator, git helpers
    ├── config_preflight_test.go
    ├── git_fs_exec_test.go
    ├── schema_prompts_agy_test.go
    ├── integrity_gates_test.go
    ├── spec_docs_stages_test.go
    ├── setup_test_lock_stages_test.go
    ├── impl_level1_finalize_test.go
    └── resume_signals_e2e_test.go
```

## 3. Core Domain Types & Public Signatures

These exported package paths, types, constants, and function signatures define the stable contract between `internal/` packages and `tests/`.

### 3.1 `internal/model`

```go
package model

type Status string
const (
    StatusRunning     Status = "running"
    StatusInterrupted Status = "interrupted"
    StatusFailed      Status = "failed"
    StatusCompleted   Status = "completed"
)

type Stage string
const (
    StageInit               Stage = "init"
    StageSpecLoop           Stage = "spec_loop"
    StageArchitecture       Stage = "architecture"
    StagePlanning           Stage = "planning"
    StageRules              Stage = "rules"
    StageMilestone0         Stage = "milestone_0"
    StageTestMilestones     Stage = "test_milestones"
    StageLockTests          Stage = "lock_tests"
    StageImplementationLoop Stage = "implementation_loop"
    StageFinalize           Stage = "finalize"
    StageDone               Stage = "done"
)

type Substep string
const (
    SubstepNone       Substep = ""
    SubstepAudit      Substep = "audit"
    SubstepFix        Substep = "fix"
    SubstepFinalAudit Substep = "final_audit"
    SubstepDev        Substep = "dev"
    SubstepVerify     Substep = "verify"
)

type WorkflowState struct {
    SchemaVersion    int     `json:"schema_version"`
    Status           Status  `json:"status"`
    ExitCode         int     `json:"exit_code"`
    Level            int     `json:"level"`
    SpecIters        int     `json:"spec_iters"`
    NextStage        Stage   `json:"next_stage"`
    NextSpecIter     int     `json:"next_spec_iter"`
    NextMilestone    int     `json:"next_milestone"`
    NextSubstep      Substep `json:"next_substep"`
    GitHeadRef       string  `json:"git_head_ref"`
    LastCommitSHA    string  `json:"last_commit_sha"`
    TestsLockSHA     string  `json:"tests_lock_sha"`
    PrevMilestoneSHA string  `json:"prev_milestone_sha"`
    MilestonesSHA256 string  `json:"milestones_sha256"`
    TestsLocked      bool    `json:"tests_locked"`
    UpdatedAt        string  `json:"updated_at"`
    LastError        string  `json:"last_error"`
}

type Blocker struct {
    ID          string `json:"id"`
    Category    string `json:"category"`
    Location    string `json:"location"`
    Issue       string `json:"issue"`
    RequiredFix string `json:"required_fix"`
}

type AuditReport struct {
    Status   string    `json:"status"`
    Blockers []Blocker `json:"blockers"`
    Nits     []string  `json:"nits"`
}

type Milestone struct {
    ID            int    `json:"id"`
    Tag           string `json:"tag"`
    Title         string `json:"title"`
    TestCmd       string `json:"test_cmd"`
    CommitSummary string `json:"commit_summary"`
}

type MilestonesManifest struct {
    BuildCmd       string      `json:"build_cmd"`
    LintCmd        string      `json:"lint_cmd"`
    TestCompileCmd string      `json:"test_compile_cmd"`
    FullTestCmd    string      `json:"full_test_cmd"`
    Milestones     []Milestone `json:"milestones"`
}

type RulesDoc struct {
    ProjectRules []string `json:"project_rules"`
}

type KeyFile struct {
    Path           string `json:"path"`
    Responsibility string `json:"responsibility"`
}

type MilestoneReport struct {
    Summary               string    `json:"summary"`
    KeyFiles              []KeyFile `json:"key_files"`
    ContractsAndDecisions []string  `json:"contracts_and_decisions"`
}

type ExitError struct {
    Code    int
    Message string
    Cause   error
}
func (e *ExitError) Error() string
func (e *ExitError) Unwrap() error
func NewExitError(code int, msg string, cause error) *ExitError
```

### 3.2 `internal/cli`

```go
package cli

type Config struct {
    ProjectDir        string
    Level             int
    LevelExplicit     bool
    SpecIters         int
    SpecItersExplicit bool
    MaxRetries        int
    StepTimeout       time.Duration
    Resume            bool
    AgyBin            string
    EffortAudit       string
    EffortBuild       string
    ModelAudit        string
    ModelBuild        string
    AgyNoServer       bool
    AgySandbox        bool
    AllowDirtySpec    bool
    PromptsDir        string
    Now               string
}

func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int
func LoadConfig(args []string, getenv func(string) string) (Config, error)
```

### 3.3 `internal/fsx`, `internal/execx`, `internal/gitx`

```go
// internal/fsx
func AtomicWriteFile(path string, data []byte, perm os.FileMode) error
type FileLock struct { ... }
func AcquireLock(path string) (*FileLock, error)
func (l *FileLock) Release() error
func LockDir(dir string) error
func UnlockDirTopDown(dir string) error
func IsDirLocked(dir string) (bool, error)

// internal/execx
type CmdSpec struct {
    Dir     string
    Name    string
    Args    []string
    Env     []string
    Timeout time.Duration
    LogPath string
}
type CmdResult struct {
    ExitCode   int
    TimedOut   bool
    StdoutTail []byte
    StderrTail []byte
}
func RunCommand(ctx context.Context, spec CmdSpec) (CmdResult, error)

// internal/gitx
type StatusEntry struct {
    XY       string
    Path     string
    OrigPath string
}
type Repo struct { ... }
func NewRepo(projectDir string, now string) *Repo
func (r *Repo) Init(ctx context.Context) error
func (r *Repo) SymbolicRefHead(ctx context.Context) (string, error)
func (r *Repo) RevParseHead(ctx context.Context) (string, error)
func (r *Repo) StatusPorcelain(ctx context.Context) ([]StatusEntry, error)
func (r *Repo) DiffNames(ctx context.Context, rev string, paths []string) ([]string, error)
func (r *Repo) DiffPatch(ctx context.Context, fromRev, toRev string) ([]byte, error)
func (r *Repo) ResetIndex(ctx context.Context) error
func (r *Repo) RestoreBranchAndResetHard(ctx context.Context, headRef, sha string) error
func (r *Repo) CleanUntracked(ctx context.Context, excludes []string) error
func (r *Repo) StagePaths(ctx context.Context, paths []string) error
func (r *Repo) Commit(ctx context.Context, message string) (string, error)
```

### 3.4 `internal/schema`, `internal/prompts`, `internal/agy`, `internal/integrity`, `internal/logs`

```go
// internal/schema
func MaterializeSchemas(schemasDir string) error
func ValidateAuditReport(raw []byte) (model.AuditReport, error)
func ValidateMilestones(raw []byte) (model.MilestonesManifest, error)
func ValidateRulesDoc(raw []byte) (model.RulesDoc, error)
func ValidateMilestoneReport(raw []byte) (model.MilestoneReport, error)

// internal/prompts
type Context struct {
    ProjectName      string
    Stage            string
    Iteration        int
    Milestone        model.Milestone
    PrevCommitSHA    string
    DiffPath         string
    ReportPath       string
    RetryAttempt     int
    RetryDiagnostics string
    FullLogPath      string
}
type Loader struct { ... }
func NewLoader(overrideDir string) (*Loader, error)
func (l *Loader) Render(templateName string, data Context) (string, error)

// internal/agy
type SessionMode string
const (
    ModePlan SessionMode = "plan"
    ModeAuto SessionMode = "auto"
)
type CallRequest struct {
    StepName   string
    Mode       SessionMode
    Effort     string
    Model      string
    Prompt     string
    SchemaPath string
    LogPath    string
    AgyLogPath string
}
type CallOutcome struct {
    RawJSON    []byte
    ExitClass  string // "ok" | "timeout" | "auth" | "crash" | "schema"
    ExitCode   int
    Diagnostic string
}
type Client struct { ... }
func NewClient(cfg cli.Config) *Client
func (c *Client) Invoke(ctx context.Context, req CallRequest) (CallOutcome, error)
func ExtractStructuredJSON(stdout []byte) ([]byte, error)

// internal/integrity
type ControlSnapshot struct { ... }
func TakeControlSnapshot(projectDir string, diffPatchPath string) (*ControlSnapshot, error)
func VerifyControlSnapshot(projectDir string, snap *ControlSnapshot) error
func RestoreControlSnapshot(projectDir string, snap *ControlSnapshot) error
func ScanLongDashesString(s string) (bool, rune)
func ScanLongDashesFile(path string) (int, rune, error) // 0 if clean, else 1-based line
func CheckHeadingParity(planContent, testsPlanContent string, manifest model.MilestonesManifest) error
func CheckGitignoreEntries(projectDir string) error

// internal/logs
func RenderRulesMD(doc model.RulesDoc) string
func AppendLogEntry(path, tag, title, role string, report model.MilestoneReport) error
```

## 4. State Machine & Control Flow

### 4.1 Forward-Cursor State Transitions

`.workflow/state.json` always stores the **next** unit of work to execute:

| Completed Step | Persisted `next_stage` | `next_spec_iter` / `next_milestone` | `next_substep` |
| :--- | :--- | :--- | :--- |
| Stage 0 `init` | `spec_loop` | `next_spec_iter = 1` | `audit` |
| Stage 1 `audit` (`len(blockers) == 0`) | `architecture` | `0` | `""` |
| Stage 1 `audit` (`len(blockers) > 0`) | `spec_loop` | `i` | `fix` |
| Stage 1 `fix` (`i < spec_iters`) | `spec_loop` | `i + 1` | `audit` |
| Stage 1 `fix` (`i == spec_iters`) | `spec_loop` | `spec_iters` | `final_audit` |
| Stage 1 `final_audit` (pass or `--allow-dirty-spec`) | `architecture` | `0` | `""` |
| Stage 2 `architecture` | `planning` | `0` | `""` |
| Stage 3 `planning` | `rules` | `0` | `""` |
| Stage 4 `rules` | `milestone_0` | `0` | `""` |
| Stage 5 `milestone_0` | `test_milestones` | `next_milestone = 1` | `""` |
| Stage 6 `test_milestones` (`k < N`) | `test_milestones` | `k + 1` | `""` |
| Stage 6 `test_milestones` (`k == N`) | `lock_tests` | `0` | `""` |
| Stage 7 `lock_tests` | `implementation_loop` | `next_milestone = 1` | `dev` |
| Stage 8a `dev` (`level == 0`, `k < N`) | `implementation_loop` | `k + 1` | `dev` |
| Stage 8a `dev` (`level == 0`, `k == N`) | `finalize` | `0` | `""` |
| Stage 8a `dev` (`level == 1`) | `implementation_loop` | `k` | `verify` |
| Stage 8b `verify` (`len(blockers) == 0`, `k < N`) | `implementation_loop` | `k + 1` | `dev` |
| Stage 8b `verify` (`len(blockers) == 0`, `k == N`) | `finalize` | `0` | `""` |
| Stage 8b `verify` (`len(blockers) > 0`) | `implementation_loop` | `k` | `fix` |
| Stage 8c `fix` (`k < N`) | `implementation_loop` | `k + 1` | `dev` |
| Stage 8c `fix` (`k == N`) | `finalize` | `0` | `""` |
| Stage 9 `finalize` (pass) | `done` | `0` | `""` |

### 4.2 Signal Handling & Guaranteed Unlock

* `orchestrator.Run` subscribes to `syscall.SIGINT` and `syscall.SIGTERM` via `signal.Notify` so it can record the exact signal received and cancel `runCtx` immediately.

* A top-level `defer` and `o.fail` check if `tests/` is locked; on any non-zero exit or signal cancellation, Keel calls `fsx.UnlockDirTopDown(<project-dir>/tests)`, sets `state.TestsLocked = false`, persists `state.json` atomically (`status = "interrupted"` with exit code `130` for `SIGINT` or `143` for `SIGTERM`, or `"failed"` with the mapped exit code on error), and releases `.workflow/run.lock`.

### 4.3 Retry & Reset Policy Matrix

Every LLM stage runs inside a shared `runWithRetries(maxRetries, ...)` loop:

* **Full Clean Reset + Control-File Restoration** (triggered on: timeout, non-auth `agy` crash, invalid JSON/schema failure, `HEAD`/branch/control-file tampering, read-only stage mutation, or write-stage violation of frozen/governance/`tests/`/`dev-log.md` paths):

  1. Unlock `tests/` if locked.

  2. Restore branch and worktree explicitly: `git symbolic-ref HEAD <state.git_head_ref>`, `git reset --hard <state.last_commit_sha>`, `git clean -fd -e .workflow/ -e .keel.json`.

  3. Restore modified/deleted control files from in-memory byte snapshots (delete `.keel.json` if absent before call), delete unauthorized files in `.workflow/schemas/` and `.workflow/reports/`, and if in Stage 8b regenerate `.workflow/reports/diff-mK.patch` from `git diff <prev_milestone_sha>..<state.last_commit_sha>`.

  4. Re-lock `tests/` if in Stage 8.

* **Incremental Retry (Preserve Authorized Dirty Files)** (triggered on: `build_cmd`/`lint_cmd`/`test_compile_cmd`/`test_cmd` failure, Stage 6 red-test check failure, long-dash hit, empty diff, or leftover post-command untracked artifacts):

  * In Stage 6, clean any runner-generated untracked artifacts outside `new_test_files`.

  * Keep authorized dirty files intact and pass bounded diagnostics (<= 16 KiB UTF-8) + `.workflow/logs/<step>.log` path to the next fresh `agy` session.

## 5. Subsystem Details

### 5.1 `internal/execx` (Process Groups & Bounded Logs)

* Sets `cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}` on every subprocess (`agy`, `git`, `/bin/sh`).

* Streams `stdout` and `stderr` directly to `.workflow/logs/<step>.log` while simultaneously feeding a 16 KiB circular tail buffer in RAM.

* On context cancellation or `Timeout` expiry (`step_timeout + 15s` for `agy`; `step_timeout` for shell commands), sends `syscall.Kill(-pid, syscall.SIGTERM)`, waits up to 5 seconds, then sends `syscall.Kill(-pid, syscall.SIGKILL)`.

### 5.2 `internal/agy` (JSON Extraction & Classification)

* `ExtractStructuredJSON(stdout []byte)` parses `stdout` as a JSON object:

  1. If key `"structured_output"` exists and is non-null: use its value (if JSON string, unquote/decode it as JSON).

  2. Else if key `"result"` exists and is non-null: use its value (if JSON string, unquote/decode it as JSON).

  3. Else use the top-level JSON object directly.

* Exit classification strictly follows priority order:

  1. Timeout (`TimedOut == true`) -> `"timeout"` (retryable; exit `7` if exhausted).

  2. Non-zero exit matching case-insensitive auth/quota tokens (`not logged in`, `authentication`, `unauthorized`, `http 401`, `quota`, `rate limit`, `http 429`, `usage limit`, `agy login`) in `StdoutTail`, `StderrTail`, or bounded tail of `.agy.log` -> `"auth"` (zero retries; exit `3`).

  3. Other non-zero exit -> `"crash"` (retryable; exit `8` if exhausted).

  4. Exit `0` + JSON/schema validation failure -> `"schema"` (retryable; exit `5` if exhausted).

### 5.3 `internal/integrity` (Symmetric Post-Command & Dual-Baseline Checks)

* **Control-File Byte Snapshots:** Before each `agy` call, `TakeControlSnapshot` reads exact bytes of `.git/info/exclude`, `.keel.json` (plus `Exists bool`), `.workflow/state.json`, all `.workflow/schemas/*`, all `.workflow/reports/*.json`, exact directory listings for `.workflow/schemas/` and `.workflow/reports/`, and SHA-256 of `.workflow/reports/diff-mK.patch` when present.

* **Symmetric Post-Command Verification:** In Stages 5, 6, 8a, and 8c, `keel` runs `VerifyControlSnapshot` and `HEAD`/branch checks both immediately after `agy` exits AND again after `build_cmd`/`lint_cmd`/`test_compile_cmd`/`test_cmd` complete, ensuring LLM-authored build scripts or tests cannot silently tamper with Git or `.workflow/`.

* **Stage 6 `pytest` Detection:** Uses compiled regex `(?i)\bpytest\b` against `mK.TestCmd`. If matched, only exit code `1` satisfies the red-test gate; otherwise exit codes `1..125` satisfy it.

* **Long-Dash Scanner:** Scans UTF-8 text for runes `'\u2014'` and `'\u2013'`. File scanning skips binary files (any file containing a `0x00` byte in its first 8,192 bytes).

### 5.4 `internal/prompts` (32 KiB Prompt Budget)

* Embeds all 10 `.tmpl` files via `go:embed templates/*.tmpl`.

* If `--prompts-dir` is set, any matching filename overrides the embedded template; all 10 templates are parsed and validated in preflight (exit `2` on syntax error).

* `Render` truncates `RetryDiagnostics` to <= 16,384 bytes on a valid UTF-8 rune boundary (appending a pointer to `FullLogPath`), renders the template, and asserts `len(rendered) <= 32768` bytes (returning exit `1` if exceeded).

## 6. Test Architecture & Tooling Conventions

### Build, Lint, and Test Commands

* **Build:** `go build ./cmd/keel`

* **Lint:** `go vet ./...`

* **Test Suite Compilation:** `go test -run=^$ ./tests/...`

* **Full Test Suite:** `go test -v -race ./tests/...`

* **Per-Attempt Log Preservation:** In Stage 8 (`internal/pipeline/stage_impl.go`), retry attempts (`attempt > 0`) append `-retry<attempt>` to log filenames so passing retries do not overwrite failure logs referenced by retry prompts.

### Dependencies & Tooling

* Standard library only for core CLI, JSON, `text/template`, `os/exec`, `syscall` (`flock`, `Setpgid`, `Kill`).

* Pure-Go strict JSON Schema validation implemented directly in `internal/schema` (no CGO, no external runtime services).

### Test Harness Conventions (`tests/testutil/harness.go`)

* Every test runs inside an isolated `t.TempDir()` with `GIT_CONFIG_GLOBAL=/dev/null` and explicit repo-local `user.name` / `user.email`.

* Mock `agy` binaries are small compiled Go helper binaries or POSIX shell scripts generated in `t.TempDir()` and passed via `--agy-bin`. They record received `argv` and `cwd` to a JSON trace file, simulate structured JSON output, file mutations, auth failures, crashes, timeouts, tampering, or large stderr streams deterministically.

* Deterministic timestamps are tested via `--now 2026-12-24T00:00:00Z`.