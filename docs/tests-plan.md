# Keel Test Suite Guide

Reference documents: [docs/spec.md](spec.md) (v0.4.0) and [docs/architecture.md](architecture.md).

This document maps Keel's test suite across milestones `m1` through `m8`, helping human contributors locate coverage quickly and giving future LLM sessions a clear reference for existing test boundaries.

## General Conventions

- All tests live under `tests/` and run inside isolated `t.TempDir()` workspaces using helpers in `tests/testutil/harness.go`.
- Tests use deterministic mock `agy` binaries via `--agy-bin` and never invoke a live LLM or access external networks.
- Tests compile cleanly against package stubs (`go test -run=^$ ./tests/...`) and run with the race detector (`go test -v -race ./tests/...`).

## m1: Config Precedence, Subcommands & Preflight (`tests/config_preflight_test.go`)

Top-level prefix: `TestConfigPreflight`

- Configuration precedence (`CLI > KEEL_* > .keel.json > defaults`), unknown `.keel.json` field rejection, `resume` in `.keel.json` rejection, and bounds validation (`level`, `spec_iters`, `max_retries`, `step_timeout`, effort enums).
- Read-only preflight failures (exit `2`) without creating `.git` or `.workflow/`: missing `<project-dir>`, missing/empty `spec.md`, `spec.md` containing `U+2014` or `U+2013`, missing `agy` binary, invalid `--prompts-dir` template, non-Git directory with extra `notes.txt`, existing `.git` repo with detached `HEAD`, and existing `.git` repo with dirty tracked/untracked files.
- Stage 0 `init`: initializes `.git` if absent, writes `.workflow/` and `.keel.json` to both `.gitignore` and `.git/info/exclude`, commits `chore(init): add initial spec` (or skips empty commit if already committed), and initializes `.workflow/state.json`.

## m2: Filesystem Atomics, Process-Group Runner & Isolated Git (`tests/git_fs_exec_test.go`)

Top-level prefix: `TestGitFsExec`

- `fsx.AtomicWriteFile`: leaves no `.tmp` files and overwrites atomically.
- `fsx.AcquireLock`: rejects a second concurrent acquisition immediately (`flock(LOCK_EX | LOCK_NB)`) and releases cleanly.
- `fsx.LockDir` (`a-w`) and `fsx.UnlockDirTopDown` (`u+w` directories before files) so nested files can be deleted without `EACCES`, plus `IsDirLocked`.
- `execx.RunCommand`: keeps a 16 KiB tail in RAM while writing full >64 KiB output to disk, and kills the entire child process group (`-pid`) on timeout so grandchild processes do not leak.
- `gitx.Repo`: `StatusPorcelain` NUL-delimited parsing (modified, untracked, renamed paths), `Commit` with `--now` deterministic timestamps and `--no-gpg-sign`, and `RestoreBranchAndResetHard` recovering from a switched branch or detached `HEAD`.

## m3: Schema Validation, Prompt Budget & `agy` Client (`tests/schema_prompts_agy_test.go`)

Top-level prefix: `TestSchemaPromptsAgy`

- `schema.MaterializeSchemas` writes all 4 schemas; strict validators reject unknown fields (`additionalProperties: false`), non-sequential milestone IDs, multi-line `title`/`commit_summary` (`\n`, `\r`), and long dashes.
- `prompts.NewLoader` overrides matching templates from `--prompts-dir` while falling back to embedded defaults, and fails on invalid template syntax.
- `prompts.Render` truncates 512 KiB `RetryDiagnostics` to <= 16 KiB on a valid UTF-8 boundary, references `FullLogPath`, and enforces the 32 KiB total prompt cap.
- `agy.ExtractStructuredJSON` precedence (`structured_output` -> `result` -> top-level object, including stringified JSON) and `agy.Client.Invoke` flags (`--disable-slash-commands`, `--no-server`, `--print-timeout`, `--log-file`, never `-c`/`-r`/`--resume`), plus exit classification priority (`timeout` -> `auth` -> `crash` -> `schema`).

## m4: Integrity Snapshots, Long-Dash Scanner, Gates & Logs (`tests/integrity_gates_test.go`)

Top-level prefix: `TestIntegrityGates`

- `TakeControlSnapshot`, `VerifyControlSnapshot`, and `RestoreControlSnapshot`: detects and restores modified/deleted `.workflow/reports/*.json`, `.workflow/schemas/*`, `.keel.json`, `.git/info/exclude`, deletes unauthorized added files, deletes `.keel.json` if absent before snapshot, and verifies `diff-mK.patch` SHA-256.
- `ScanLongDashesString` and `ScanLongDashesFile` (detects `U+2014` and `U+2013` with exact 1-based line numbers; skips binary files containing NUL bytes in the first 8 KiB).
- `CheckHeadingParity` (permits `## Overview`, enforces exact ordered `^## m[0-9]+:` parity across `plan.md`, `tests-plan.md`, and `milestones.json`, rejects missing/extra/duplicate milestone headings) and `CheckGitignoreEntries`.
- `logs.RenderRulesMD` exact canonical header and `logs.AppendLogEntry` formatting for `dev`, `test`, and `level1-fix` without wall-clock timestamps.

## m5: Spec Loop & Document Stages (`tests/spec_docs_stages_test.go`)

Top-level prefix: `TestSpecDocsStages`

- Stage 1 `spec_loop`: Iteration 1 blocker -> `fix` commit `docs(spec): apply audit iteration 1` -> Iteration 2 zero blockers -> early exit to Stage 2.
- Stage 1 dirty-spec halt: blockers through `spec_iters` and `spec-audit-final.json` exits `4` with no `architecture.md` when `--allow-dirty-spec=false`; advances when `--allow-dirty-spec=true`.
- Stage 2 `architecture`, Stage 3 `planning` (rejects path violations and heading mismatches, records `milestones_sha256`), and Stage 4 `rules` (rejects long dashes in `rules_doc` in memory before writing `RULES.md`).
- Retry behavior on schema failure (exit `5` after `max_retries`), auth failure (immediate exit `3`, zero retries), non-auth crash (exit `8` after `max_retries`), and timeout (exit `7` after `max_retries`).

## m6: Setup, Upfront Test Milestones & Test Locking (`tests/setup_test_lock_stages_test.go`)

Top-level prefix: `TestSetupTestLockStages`

- Stage 5 `milestone_0`: enforces governance path exclusions, `.gitignore` preservation, `build_cmd`/`lint_cmd`, fails gate if `build_cmd` leaves unignored untracked artifacts, appends `## m0:` to `dev-log.md`, commits `chore(m0): initialize project setup and stubs`.
- Stage 6 `test_milestones`: requires >= 1 new untracked file under `tests/`, rejects edits to prior `tests/` files or outside `tests/`, enforces `test_compile_cmd`, enforces red-test exit code (`1` only for `pytest` commands; `1..125` for others), appends to `tests-log.md`, and cleans runner-generated untracked artifacts via `git clean` after commit.
- Stage 7 `lock_tests`: records `tests_lock_sha` and `prev_milestone_sha`, sets `tests_locked = true`, and strips write bits on `tests/`.

## m7: Implementation Loop, Level 1 Verification & Finalize (`tests/impl_level1_finalize_test.go`)

Top-level prefix: `TestImplLevel1Finalize`

- Stage 8a `dev` (`--level 0`): dual-baseline immutability across `m1` and `m2` (allows Keel to append `dev-log.md` after `m1` without deadlocking `m2`), cumulative `m1..mK` test execution (failing `m1` test during `m2` fails gate and preserves authorized dirty files), and post-command untracked artifact rejection.
- Tampering recovery during Stage 8a: catches edits to `tests/`, `milestones.json`, `dev-log.md`, `.workflow/reports/spec-audit-1.json`, or `git checkout -b evil && git commit`, restores control files, unlocks `tests/`, restores `git_head_ref`/`last_commit_sha`, re-locks `tests/`, and retries.
- Stage 8b `verify` and Stage 8c `fix` (`--level 1`): writes `diff-m1.patch` (never inlined in argv), commits `fix(m1): resolve verification findings` with `## m1 (fix):` in `dev-log.md` before `dev_m2`, diffs `fix(m1)..HEAD` for `verify_m2`, and skips `fix(m2)` when 0 blockers.
- Stage 9 `finalize`: verifies `milestones_sha256`, runs `full_test_cmd`/`lint_cmd`, unlocks `tests/`, and exits `0` (or `6` on failure with `tests/` unlocked).

## m8: Resume Reconciliation, Signals & End-to-End Integration (`tests/resume_signals_e2e_test.go`)

Top-level prefix: `TestResumeSignalsE2E`

- `--resume` after `SIGTERM` mid-`m2` with `.keel.json` present: `tests/` is writable after signal, `.keel.json` survives cleanup, `level = 1` is inherited from `state.json` without repeating `--level 1`, `m2` completes with zero duplicate log entries, and a subsequent `--resume` exits `0` as a no-op.
- `--resume` edge cases: explicit `--level` or `--spec-iters` mismatch exits `2`, manual commit / branch switch / detached `HEAD` exits `2`, `milestones.json` SHA-256 mismatch exits `2`, exit-4 resume with `--allow-dirty-spec` advances directly to Stage 2 (and exits `2` if `spec-audit-final.json` is missing/corrupt), and missing/corrupt `fix` substep reports exit `2`.
- Concurrency and CLI subcommands: active `run.lock` causes a second `keel run` to exit `2` while `keel status --json` exits `0`; `keel unlock` idempotently unlocks `tests/`.
- Full end-to-end `--level 0` and `--level 1` runs asserting conventional commit history, `RULES.md` canonical header, `dev-log.md`, `tests-log.md`, and 32 KiB argv budget under 512 KiB stderr failure.
  - Note: In `TestResumeSignalsE2EFullLevel1Run`, the assertion `!strings.Contains(diffM2, "src/m1.go")` currently triggers on a 3-line unified diff context line from the preceding `## m1 (fix)` entry in `dev-log.md`; `diff-m2.patch` itself contains only `dev-log.md` and `src/m2.go` as produced by `git diff fix(m1)..HEAD`.
