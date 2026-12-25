# Keel Implementation Plan

Reference documents: [docs/spec.md](spec.md) (v0.4.0) and [docs/architecture.md](architecture.md).

This plan records Keel's sequential milestone roadmap (`m0` through `m8`). It serves both human contributors navigating how the codebase was assembled and future LLM sessions checking milestone boundaries and verification commands.

## m0: Project Setup, Tooling & Compilable Public Stubs

- Initialize `go.mod` (`module github.com/rlpratyoosh/keel`, Go 1.23+), `.gitignore` (including `.workflow/`, `.keel.json`, build binaries, and test caches), and the directory layout defined in `docs/architecture.md`.
- Add `cmd/keel/main.go` calling `cli.Run`.
- Define compilable stubs for every exported type, constant, struct, method, and function in `docs/architecture.md` Section 3 across `internal/model`, `internal/cli`, `internal/fsx`, `internal/execx`, `internal/gitx`, `internal/schema`, `internal/prompts`, `internal/agy`, `internal/integrity`, `internal/logs`, and `internal/pipeline`.
- Add embedded JSON schema files under `internal/schema/schemas/` and template files under `internal/prompts/templates/` so `go:embed` compiles cleanly.
- Add `tests/testutil/harness.go` with reusable temp-project builders, isolated Git config helpers, and mock `agy` binary generation.
- Verification: `go build ./cmd/keel`, `go vet ./...`, and `go test -run=^$ ./tests/...` all exit `0`.

## m1: Domain Models, Config Precedence & Preflight Validation

- Implement `internal/model` (`WorkflowState`, `Stage`, `Substep`, `Status`, `AuditReport`, `MilestonesManifest`, `RulesDoc`, `MilestoneReport`, `Config`, and `ExitError`).
- Implement `internal/cli/config.go` with strict precedence (`CLI flags > KEEL_* env > .keel.json > defaults`), `DisallowUnknownFields`, explicit flag tracking (`LevelExplicit`, `SpecItersExplicit`), and validation rules from `docs/spec.md` Section 2.
- Implement `internal/cli/cli.go` subcommand dispatch (`run`, `status [--json]`, `unlock`).
- Implement `internal/pipeline/preflight.go` read-only preflight checks (directory, `spec.md` existence/non-empty/zero long dashes, `git` and `agy` executables, Git identity without ancestor leakage, `--prompts-dir` template syntax, non-Git extra-file rejection, existing `.git` detached `HEAD` and dirty-tree rejection) and Stage 0 `init`.
- Verification: `go test -v -race -run TestConfigPreflight ./tests/...` and `go vet ./...`.

## m2: Filesystem Atomics, Process-Group Runner & Isolated Git

- Implement `internal/fsx/atomic.go` (`AtomicWriteFile` via temp file + `fsync` + atomic `rename`).
- Implement `internal/fsx/lock.go` (`AcquireLock` / `Release` using non-blocking `flock(LOCK_EX | LOCK_NB)`).
- Implement `internal/fsx/perms.go` (`LockDir` recursive `a-w`, `UnlockDirTopDown` restoring `u+w` on directories before files, `IsDirLocked`).
- Implement `internal/execx/ringbuf.go` (16 KiB circular tail buffer + streaming disk tee writer) and `internal/execx/runner.go` (`Setpgid: true`, timeout handling, `SIGTERM` to `-pid` followed by 5s grace and `SIGKILL`).
- Implement `internal/gitx/git.go` and `internal/gitx/status.go` using `GIT_DIR` and `GIT_WORK_TREE` isolation, `--porcelain=v1 -z --untracked-files=all` parsing, `-c commit.gpgsign=false --no-gpg-sign`, `--now` date injection, and explicit `RestoreBranchAndResetHard`.
- Verification: `go test -v -race -run TestGitFsExec ./tests/...` and `go vet ./...`.

## m3: Strict JSON Schemas, Prompt Templates & agy Client

- Author the 4 embedded JSON schemas under `internal/schema/schemas/` (`audit_report.schema.json`, `milestones.schema.json`, `rules_doc.schema.json`, `milestone_report.schema.json`) and implement `MaterializeSchemas` plus pure-Go strict validation (`additionalProperties: false`, single-line `title`/`commit_summary`, sequential IDs).
- Author all 10 embedded prompt templates under `internal/prompts/templates/` and implement `NewLoader` (`--prompts-dir` override + preflight syntax check) and `Render` (16 KiB UTF-8 diagnostic truncation + 32 KiB total prompt cap).
- Implement `internal/agy/client.go` and `internal/agy/classify.go` (base flags, `--mode plan` vs. `--mode auto --dangerously-skip-permissions [--sandbox]`, `ExtractStructuredJSON` with `structured_output` -> `result` -> top-level precedence, and priority exit classification for timeout, auth/quota, crash, and schema errors).
- Verification: `go test -v -race -run TestSchemaPromptsAgy ./tests/...` and `go vet ./...`.

## m4: Integrity Snapshots, Long-Dash Scanner, Gates & Logs

- Implement `internal/integrity/snapshot.go` (`TakeControlSnapshot`, `VerifyControlSnapshot`, `RestoreControlSnapshot`) capturing exact bytes of `.git/info/exclude`, `.keel.json` (including absence), `.workflow/state.json`, `.workflow/schemas/*`, `.workflow/reports/*.json`, directory file lists, and `diff-mK.patch` SHA-256.
- Implement `internal/integrity/dash.go` (`ScanLongDashesString`, `ScanLongDashesFile` skipping binary files with NUL bytes in the first 8 KiB).
- Implement `internal/integrity/gates.go` (stage-scoped path gates, dual-baseline immutability against `tests_lock_sha` and `HEAD`, `.gitignore` exact-line checks, and `^## m[0-9]+:` heading parity check).
- Implement `internal/logs/markdown.go` (`RenderRulesMD` with exact canonical `## Mandatory Base Rules` header, deterministic `AppendLogEntry` for `dev-log.md` and `tests-log.md`).
- Verification: `go test -v -race -run TestIntegrityGates ./tests/...` and `go vet ./...`.

## m5: Orchestrator Retry Engine, Spec Loop & Document Stages (Stages 1-4)

- Implement the core stage dispatch loop and `runWithRetries` matrix in `internal/pipeline/orchestrator.go` (full clean reset + control-file restoration vs. incremental retry preserving authorized dirty files).
- Implement `internal/pipeline/stage_spec.go` (Stage 1 `spec_loop`: alternating `audit`, `fix`, early exit on 0 blockers, `final_audit`, exit `4` halt unless `--allow-dirty-spec=true`).
- Implement `internal/pipeline/stage_docs.go` (Stage 2 `architecture`, Stage 3 `planning` with `milestones.json` validation + heading parity + `milestones_sha256` recording, Stage 4 `rules` writing `RULES.md` deterministically).
- Verification: `go test -v -race -run TestSpecDocsStages ./tests/...` and `go vet ./...`.

## m6: Setup, Upfront Test Milestones & Test Locking (Stages 5-7)

- Implement `internal/pipeline/stage_setup.go` (Stage 5 `milestone_0`: path gate, `.gitignore` preservation, `build_cmd`/`lint_cmd`, symmetric post-command integrity and `git status` parity check, `dev-log.md` append, atomic commit).
- Implement `internal/pipeline/stage_tests.go` (Stage 6 `test_milestones`: new untracked files under `tests/` only, `test_compile_cmd`, red-test check with `(?i)\bpytest\b` exit `1` vs. `1..125`, `tests-log.md` append, staging only `new_test_files` + `tests-log.md`, post-commit `git clean -fd -e .workflow/ -e .keel.json`; Stage 7 `lock_tests`: record `tests_lock_sha`/`prev_milestone_sha`, recursive `a-w` lock).
- Verification: `go test -v -race -run TestSetupTestLockStages ./tests/...` and `go vet ./...`.

## m7: Implementation Loop, Level 1 Verification & Finalize (Stages 8-9)

- Implement `internal/pipeline/stage_impl.go`:
  - Stage 8a `dev`: dual-baseline immutability check, `build_cmd`/`lint_cmd`, cumulative `m1..mK` `test_cmd`, symmetric post-command integrity and `git status` parity check, `dev-log.md` append, `feat(mK): <commit_summary>` commit, per-attempt retry log preservation.
  - Stage 8b `verify` (Level 1): write `git diff <prev_milestone_sha>..HEAD` to `.workflow/reports/diff-mK.patch`, run read-only `audit_report` session, save `verify-mK.json`, verify clean tree and snapshots.
  - Stage 8c `fix` (Level 1): single bounded fix pass resolving `verify-mK.json` blockers, full 8a dev gate, `## mK (fix):` log entry, `fix(mK): resolve verification findings` commit.
- Implement `internal/pipeline/stage_finalize.go` (Stage 9 `finalize`: verify `milestones_sha256`, run `full_test_cmd` and `lint_cmd`, unlock `tests/`, persist final `completed`/`failed` state).
- Verification: `go test -v -race -run TestImplLevel1Finalize ./tests/...` and `go vet ./...`.

## m8: Resume Reconciliation, Signal Handling & End-to-End Integration

- Implement `internal/pipeline/resume.go` (all 11 resume steps from `docs/spec.md` Section 5: lock, completed no-op, `level`/`spec_iters` reconciliation, exit-4 `spec-audit-final.json` validation and `--allow-dirty-spec` promotion, `HEAD`/branch verification, schema/exclude materialization, unlock-before-reset, `milestones_sha256` check, required saved report validation for `fix` substeps, Stage 8 re-lock).
- Wire `SIGINT`/`SIGTERM` handling and guaranteed `defer` unlock + state persistence (`tests_locked = false`, exit `130`/`143`) in `internal/pipeline/orchestrator.go`.
- Ensure `keel status [--json]` and `keel unlock` handle all documented edge cases cleanly.
- Verification: `go test -v -race ./tests/...` and `go vet ./...`.
