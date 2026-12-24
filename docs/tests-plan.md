# Keel Test-Writer Plan

Anchor: `spec.md` (v0.4.0) and `architecture.md`

All tests live under `tests/`, run in isolated `t.TempDir()` workspaces using `tests/testutil/harness.go`, and must compile cleanly against `m0` stubs (`go test -run=^$ ./tests/...`) while failing red before their corresponding implementation milestone is completed.

## m1: Config Precedence, Subcommands & Preflight Tests

- Target file: `tests/config_preflight_test.go` (top-level test prefix `TestConfigPreflight`).
- Test config precedence (`CLI > KEEL_* > .keel.json > defaults`), unknown `.keel.json` field rejection, `resume` in `.keel.json` rejection, and bounds validation (`level`, `spec_iters`, `max_retries`, `step_timeout`, effort enums).
- Test read-only preflight failures (exit `2`) without creating `.git` or `.workflow/`: missing `<project-dir>`, missing/empty `spec.md`, `spec.md` containing U+2014 or U+2013, missing `agy` binary, invalid `--prompts-dir` template, non-Git directory with extra `notes.txt`, existing `.git` repo with detached `HEAD`, and existing `.git` repo with dirty tracked/untracked files.
- Test Stage 0 `init`: creates `.git` if absent, writes `.workflow/` and `.keel.json` to both `.gitignore` and `.git/info/exclude`, commits `chore(init): add initial spec` (or skips empty commit if already committed), and initializes `.workflow/state.json`.

## m2: Filesystem Atomics, Process-Group Runner & Isolated Git Tests

- Target file: `tests/git_fs_exec_test.go` (top-level test prefix `TestGitFsExec`).
- Test `fsx.AtomicWriteFile` leaves no `.tmp` files and overwrites atomically.
- Test `fsx.AcquireLock` blocks a second concurrent acquisition immediately (`flock(LOCK_EX | LOCK_NB)`) and releases cleanly.
- Test `fsx.LockDir` (`a-w`) and `fsx.UnlockDirTopDown` (`u+w` directories before files) so nested files can be deleted without `EACCES`, plus `IsDirLocked`.
- Test `execx.RunCommand`: captures 16 KiB tail in RAM while writing full >64 KiB output to disk log, kills entire child process group (`-pid`) on timeout so grandchild processes do not leak.
- Test `gitx.Repo`: `StatusPorcelain` NUL-delimited parsing (modified, untracked, renamed paths), `Commit` with `--now` deterministic timestamps and `--no-gpg-sign`, and `RestoreBranchAndResetHard` recovering from a switched branch or detached `HEAD`.

## m3: Schema Validation, Prompt Budget & agy Client Tests

- Target file: `tests/schema_prompts_agy_test.go` (top-level test prefix `TestSchemaPromptsAgy`).
- Test `schema.MaterializeSchemas` writes all 4 schemas and strict validators reject unknown fields (`additionalProperties: false`), non-sequential milestone IDs, multi-line `title`/`commit_summary` (`\n`, `\r`), and long dashes.
- Test `prompts.NewLoader` overrides matching templates from `--prompts-dir` while falling back to embedded defaults, and fails on invalid template syntax.
- Test `prompts.Render` truncates 512 KiB `RetryDiagnostics` to <= 16 KiB on a valid UTF-8 boundary, references `FullLogPath`, and enforces the 32 KiB total prompt cap.
- Test `agy.ExtractStructuredJSON` precedence (`structured_output` -> `result` -> top-level object, including stringified JSON) and `agy.Client.Invoke` flags (`--disable-slash-commands`, `--no-server`, `--print-timeout`, `--log-file`, never `-c`/`-r`/`--resume`) plus exit classification priority (`timeout` -> `auth` -> `crash` -> `schema`).

## m4: Integrity Snapshots, Long-Dash Scanner, Gates & Logs Tests

- Target file: `tests/integrity_gates_test.go` (top-level test prefix `TestIntegrityGates`).
- Test `TakeControlSnapshot`, `VerifyControlSnapshot`, and `RestoreControlSnapshot`: detects and restores modified/deleted `.workflow/reports/*.json`, `.workflow/schemas/*`, `.keel.json`, `.git/info/exclude`, deletes unauthorized added files, deletes `.keel.json` if absent prior to snapshot, and verifies `diff-mK.patch` SHA-256.
- Test `ScanLongDashesString` and `ScanLongDashesFile` (detects U+2014 and U+2013 with exact 1-based line numbers; skips binary files containing NUL bytes in first 8 KiB).
- Test `CheckHeadingParity` (accepts `## Overview`, enforces exact ordered `^## m[0-9]+:` parity across `plan.md`, `tests-plan.md`, and `milestones.json`, rejects missing/extra/duplicate milestone headings) and `CheckGitignoreEntries`.
- Test `logs.RenderRulesMD` exact canonical header and `logs.AppendLogEntry` formatting for `dev`, `test`, and `level1-fix` without wall-clock timestamps.

## m5: Spec Loop & Document Stages (Stages 1-4) Tests

- Target file: `tests/spec_docs_stages_test.go` (top-level test prefix `TestSpecDocsStages`).
- Test Stage 1 `spec_loop`: Iteration 1 blocker -> `fix` commit `docs(spec): apply audit iteration 1` -> Iteration 2 zero blockers -> early exit to Stage 2.
- Test Stage 1 dirty-spec halt: blockers through `spec_iters` and `spec-audit-final.json` exits `4` with no `architecture.md` when `--allow-dirty-spec=false`; advances when `--allow-dirty-spec=true`.
- Test Stage 2 `architecture`, Stage 3 `planning` (rejects path violations and heading mismatches, records `milestones_sha256`), and Stage 4 `rules` (rejects long dashes in `rules_doc` in memory before writing `RULES.md`).
- Test retry behavior on schema failure (exit `5` after `max_retries`), auth failure (immediate exit `3`, zero retries), non-auth crash (exit `8` after `max_retries`), and timeout (exit `7` after `max_retries`).

## m6: Setup, Upfront Test Milestones & Test Locking (Stages 5-7) Tests

- Target file: `tests/setup_test_lock_stages_test.go` (top-level test prefix `TestSetupTestLockStages`).
- Test Stage 5 `milestone_0`: enforces governance path exclusions, `.gitignore` preservation, `build_cmd`/`lint_cmd`, fails gate if `build_cmd` leaves unignored untracked artifacts, appends `## m0:` to `dev-log.md`, commits `chore(m0): initialize project setup and stubs`.
- Test Stage 6 `test_milestones`: requires >= 1 new untracked file under `tests/`, rejects edits to prior `tests/` files or outside `tests/`, enforces `test_compile_cmd`, enforces red-test exit code (`1` only for `pytest` commands; `1..125` for others), appends to `tests-log.md`, and cleans runner-generated untracked artifacts via `git clean` after commit.
- Test Stage 7 `lock_tests`: records `tests_lock_sha` and `prev_milestone_sha`, sets `tests_locked = true`, and strips write bits on `tests/`.

## m7: Implementation Loop, Level 1 Verification & Finalize (Stages 8-9) Tests

- Target file: `tests/impl_level1_finalize_test.go` (top-level test prefix `TestImplLevel1Finalize`).
- Test Stage 8a `dev` (`--level 0`): dual-baseline immutability across `m1` and `m2` (allows `keel` to append `dev-log.md` after `m1` without deadlocking `m2`), cumulative `m1..mK` test execution (failing `m1` test during `m2` fails gate and preserves authorized dirty files), and post-command untracked artifact rejection.
- Test tampering recovery during Stage 8a: LLM modifies `tests/`, `milestones.json`, `dev-log.md`, tampers with `.workflow/reports/spec-audit-1.json`, or runs `git checkout -b evil && git commit` -> `keel` restores control files, unlocks `tests/`, restores `git_head_ref`/`last_commit_sha`, re-locks `tests/`, and retries.
- Test Stage 8b `verify` and Stage 8c `fix` (`--level 1`): writes `diff-m1.patch` (never inlined in argv), commits `fix(m1): resolve verification findings` with `## m1 (fix):` in `dev-log.md` before `dev_m2`, diffs `fix(m1)..HEAD` for `verify_m2`, and skips `fix(m2)` when 0 blockers.
- Test Stage 9 `finalize`: verifies `milestones_sha256`, runs `full_test_cmd`/`lint_cmd`, unlocks `tests/`, and exits `0` (or `6` on failure with `tests/` unlocked).

## m8: Resume Reconciliation, Signals & End-to-End Tests

- Target file: `tests/resume_signals_e2e_test.go` (top-level test prefix `TestResumeSignalsE2E`).
- Test `--resume` after `SIGTERM` mid-`m2` with `.keel.json` present: `tests/` is writable after signal, `.keel.json` survives cleanup, `level = 1` is inherited from `state.json` without repeating `--level 1`, `m2` completes with zero duplicate log entries, and a subsequent `--resume` exits `0` as a no-op.
- Test `--resume` edge cases: explicit `--level` mismatch exits `2`, manual commit (`HEAD != last_commit_sha`) exits `2`, exit-4 resume with `--allow-dirty-spec` advances directly to Stage 2 (and exits `2` if `spec-audit-final.json` is missing/corrupt).
- Test concurrency and CLI subcommands: active `run.lock` causes second `keel run` to exit `2` while `keel status --json` exits `0`; `keel unlock` idempotently unlocks `tests/`.
- Test full end-to-end `--level 0` and `--level 1` runs asserting complete conventional commit history, `RULES.md` canonical header, `dev-log.md`, `tests-log.md`, and 32 KiB argv budget under 512 KiB stderr failure.