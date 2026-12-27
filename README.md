# Keel

> Unattended, spec-driven, multi-session software development orchestrator for the Antigravity CLI (`agy`).

![Go 1.23+](https://img.shields.io/badge/Go-1.23%2B-00ADD8?logo=go&logoColor=white)
![Zero Dependencies](https://img.shields.io/badge/dependencies-stdlib%20only-2ea44f)
![Platform Linux/POSIX](https://img.shields.io/badge/platform-Linux%20%2F%20POSIX-informational)
![Contributions Welcome](https://img.shields.io/badge/contributions-welcome-brightgreen)

> [!WARNING]
> **Project Status: Archived Experiment**
>
> [Spiel](https://github.com/rlpratyoosh/spiel) was created using Keel, however it consumed significantly more tokens than a normal human-in-the-loop workflow and generated noticeably more bugs (tested on `agy` with the Helium High model).
>
> For now, Keel is archived as a failed experiment (it may be revisited later). Anyone is free to fork it and build on top of it.

Keel turns a single `spec.md` into a tested, reviewed, milestone-by-milestone Git repository. It launches fresh, isolated `agy` sessions through spec auditing, architecture design, milestone planning, upfront test generation, test locking, sequential implementation, optional diff verification, and atomic Git checkpoints, enforcing deterministic verification gates at every step.

---

## Table of Contents

- [Why Keel?](#why-keel)
- [Use Cases](#use-cases)
- [How It Works](#how-it-works)
- [Key Safety Guardrails](#key-safety-guardrails)
- [Prerequisites](#prerequisites)
- [Installation](#installation)
- [Quick Start](#quick-start)
- [Commands](#commands)
  - [`keel run`](#keel-run)
  - [`keel status`](#keel-status)
  - [`keel unlock`](#keel-unlock)
- [Configuration Reference](#configuration-reference)
- [Custom Prompt Overrides](#custom-prompt-overrides)
- [Generated Repository Layout](#generated-repository-layout)
- [Exit Codes](#exit-codes)
- [Development & Testing](#development--testing)
- [Documentation](#documentation)
- [AI-Assisted Workflow](#ai-assisted-workflow)
- [Contributing](#contributing)

---

## Why Keel?

Long single-session AI coding runs tend to drift: context degrades, tests get quietly loosened to make failing code pass, unrequested edits sneak into unrelated files, and crashes force you to start over.

Keel avoids those failure modes by treating LLM sessions as untrusted, stateless workers inside a deterministic Go state machine:

- **Every step runs in a fresh `agy` process** with zero shared conversation history.
- **Tests are written upfront and locked** (`a-w` + Git dual-baseline verification) before implementation begins.
- **Deterministic gates** check `HEAD`/branch integrity, allowed file paths, control-file byte snapshots, forbidden long dashes (`U+2014`, `U+2013`), build/lint commands, cumulative tests, and post-command worktree cleanliness before every commit.
- **Checkpointed resume** lets you pick up from the exact failed or interrupted step with `--resume`, without duplicating logs or losing manual commits.

## Use Cases

- **Greenfield CLI, library, or service builds:** Write a clear `spec.md`, run `keel run`, and come back to a clean Git history of small conventional commits and append-only build/test logs.
- **Strict upfront-test (Option A) workflows:** Ensure tests are authored against public stubs from `architecture.md`, verified to compile and fail red, and frozen before implementation code is written.
- **Higher-assurance Level 1 runs:** Automatically diff each milestone commit against the previous milestone, run a read-only verification audit, and execute a bounded fix pass when blockers are found.
- **Unattended, recoverable automation:** Survive transient crashes, timeouts, quota/auth interruptions, or `SIGTERM`/`SIGINT` cleanly with automatic process-group cleanup and top-down `tests/` unlocking.
- **Custom team workflows:** Override any of the 10 embedded prompt templates via `--prompts-dir` while keeping all deterministic Git and integrity gates intact.

## How It Works

```mermaid
flowchart LR
    S0["0. init"] --> S1["1. spec_loop\naudit / fix"]
    S1 --> S2["2. architecture"]
    S2 --> S3["3. planning"]
    S3 --> S4["4. rules"]
    S4 --> S5["5. milestone_0\nsetup & stubs"]
    S5 --> S6["6. test_milestones\nred tests"]
    S6 --> S7["7. lock_tests\na-w + baseline SHA"]
    S7 --> S8["8. implementation_loop\ndev (+ Level 1 verify/fix)"]
    S8 --> S9["9. finalize\nfull test, lint, unlock"]
```

| Stage | Name | Mode | What Happens | Commit |
| :--- | :--- | :--- | :--- | :--- |
| `0` | `init` | Orchestrator | Read-only preflight, acquires `.workflow/run.lock`, writes schemas, updates `.gitignore` and `.git/info/exclude`, initializes Git if needed. | `chore(init): add initial spec` |
| `1` | `spec_loop` | Plan + Auto | Alternating spec audit and fix iterations (up to `--spec-iters`); exits early on 0 blockers or halts with exit `4` if blockers remain (unless `--allow-dirty-spec`). | `docs(spec): apply audit iteration <i>` |
| `2` | `architecture` | Auto | Writes `architecture.md` with module paths, types, public signatures, and test conventions. | `docs(arch): add system architecture` |
| `3` | `planning` | Auto | Writes `plan.md`, `tests-plan.md`, and `milestones.json`; checks schema and exact `^## m[0-9]+:` heading parity; records `milestones_sha256`. | `docs(plan): add build and test plans` |
| `4` | `rules` | Plan + Orchestrator | Returns structured `rules_doc` JSON; Keel deterministically writes `RULES.md` with canonical mandatory base rules. | `docs(rules): add project llm rules` |
| `5` | `milestone_0` | Auto | Builds project setup, dependencies, linter config, `.gitignore`, and compilable stubs; verifies build/lint and clean post-command tree. | `chore(m0): initialize project setup and stubs` |
| `6` | `test_milestones` | Auto | For each `m1..mN`, writes new tests under `tests/`, verifies compilation and red-test exit (`1` for `pytest`, `1..125` otherwise), cleans runner artifacts. | `test(mK): add tests for <summary>` |
| `7` | `lock_tests` | Orchestrator | Records `tests_lock_sha` and `prev_milestone_sha`, recursively strips write bits (`a-w`) on `tests/`. | *(none)* |
| `8` | `implementation_loop` | Auto (+ Plan at Level 1) | Implements `m1..mN` against build, lint, and cumulative `m1..mK` tests. At `--level 1`, writes `diff-mK.patch`, runs read-only verification (`verify-mK.json`), and performs at most one bounded fix pass if blockers exist. | `feat(mK): <summary>` / `fix(mK): resolve verification findings` |
| `9` | `finalize` | Orchestrator | Verifies `milestones_sha256`, runs `full_test_cmd` and `lint_cmd`, unlocks `tests/` (`u+w` top-down), records final status. | *(none)* |

## Key Safety Guardrails

- **Zero-trust subprocess isolation:** Every `agy`, `git`, and `/bin/sh` command runs in its own POSIX process group (`Setpgid: true`) with `SIGTERM` -> 5s grace -> `SIGKILL` cleanup on timeout or interrupt.
- **Control-file byte snapshots:** Before every `agy` session, Keel snapshots `.git/info/exclude`, `.keel.json` (including absence), `.workflow/state.json`, `.workflow/schemas/*`, `.workflow/reports/*.json`, directory listings, and `diff-mK.patch` SHA-256. Violations trigger automatic rollback and restoration.
- **Dual-baseline immutability:** During implementation, `tests/` and governance files must have zero diff against both `tests_lock_sha` and `HEAD`, with no untracked files under `tests/`.
- **Guaranteed `tests/` unlock:** Keel unlocks `tests/` top-down (directories before files) before any Git reset/clean, on normal completion, on error halt, and on `SIGINT`/`SIGTERM`. `keel unlock` recovers from `SIGKILL`.
- **Bounded memory & prompt budget:** Full subprocess output streams directly to `.workflow/logs/*.log`; RAM tails are capped at 16 KiB and rendered `agy -p` prompts are capped at 32 KiB UTF-8.
- **Append-only deterministic logs:** `dev-log.md` and `tests-log.md` omit wall-clock timestamps and are written exclusively by Keel after all gates pass.

## Prerequisites

- **OS:** Linux / POSIX (uses POSIX process groups, `flock`, and file mode bits)
- **Go:** 1.23 or newer (to install or build from source)
- **Git:** `git` on `PATH` with `user.name` and `user.email` configured
- **Antigravity CLI:** `agy` installed, executable on `PATH` (or passed via `--agy-bin`), and logged in

## Installation

### Install with `go install`

```bash
go install github.com/rlpratyoosh/keel/cmd/keel@latest
```

Make sure `$(go env GOPATH)/bin` is on your `PATH`.

### Build from Source

```bash
git clone https://github.com/rlpratyoosh/keel.git
cd keel
go build -o keel ./cmd/keel
```

Optionally install the binary into your local bin directory:

```bash
install -m 0755 keel ~/.local/bin/keel
```

Verify the installation:

```bash
keel status /nonexistent
# Prints an error and exits 2 (expected when directory does not exist).
```

## Quick Start

1. Create a fresh project directory containing a non-empty `spec.md` (using standard ASCII hyphens `-`, no em-dashes `U+2014` or en-dashes `U+2013`):

   ```bash
   mkdir my-project
   cat <<'EOF' > my-project/spec.md
   # My Project

   Describe the observable goals, interfaces, constraints, and acceptance criteria here.
   EOF
   ```

2. Run Keel (Level 0 implementation loop, or `--level 1` to add per-milestone verification audits):

   ```bash
   keel run --level 0 my-project
   ```

   Or with Level 1 milestone verification:

   ```bash
   keel run --level 1 my-project
   ```

3. Monitor progress in another terminal (read-only, safe while `keel run` is active):

   ```bash
   keel status my-project
   keel status --json my-project
   ```

4. Resume after an interruption, auth/quota halt, or dirty-spec halt:

   ```bash
   keel run --resume my-project
   ```

   If Stage 1 halted with exit code `4` due to remaining spec audit blockers and you want to proceed anyway:

   ```bash
   keel run --resume --allow-dirty-spec my-project
   ```

5. Unlock `tests/` manually if a previous process was killed with `SIGKILL`:

   ```bash
   keel unlock my-project
   ```

## Commands

```text
keel run [flags] <project-dir>
keel status [--json] <project-dir>
keel unlock <project-dir>
```

### `keel run`

Executes read-only preflight checks, acquires an exclusive non-blocking `flock` on `<project-dir>/.workflow/run.lock`, and runs or resumes the pipeline.

On a **fresh run** (`--resume=false`):
- If `<project-dir>/.git` does not exist, top-level entries must be a subset of `{spec.md, .gitignore, .keel.json, .workflow}`.
- If `<project-dir>/.git` exists, `HEAD` must not be detached and the working tree must have no staged/modified tracked files and no untracked files outside `{spec.md, .gitignore, .keel.json}` (excluding `.workflow/**`).
- `spec.md` must exist, be a non-empty regular file, and contain zero long dashes (`U+2014`, `U+2013`).

On a **resumed run** (`--resume=true`):
- Inherits `level` and `spec_iters` from `.workflow/state.json` unless explicitly passed; an explicit mismatch fails fast with exit `2` (`spec_iters` is checked during `spec_loop`).
- Verifies `HEAD` commit SHA, branch ref, `milestones.json` SHA-256 (when set), and required saved reports before resetting or modifying files.
- Is a safe no-op (exit `0`, no file mutations) if the run already has `status == "completed"`.

### `keel status`

Read-only status check. Never acquires `run.lock` or modifies files.

- Reads `.workflow/state.json` and inspects `tests/` permissions on disk.
- Reports: `status`, `exit_code`, `level`, `next_stage`, `next_spec_iter`, `next_milestone`, `next_substep`, `last_commit_sha`, `tests_locked_state`, `tests_locked_fs`, `updated_at`, and `last_error`.
- Prints `key: value` lines by default, or a single JSON object with `--json`.
- Exits `0` if valid, `2` if `<project-dir>` or `.workflow/state.json` does not exist, or `1` if `state.json` is malformed.

```bash
keel status my-project
keel status --json my-project
```

### `keel unlock`

Idempotently restores owner write permissions (`u+w`, top-down directories before files) on `<project-dir>/tests/` if it exists.

- Prints a notice and exits `0` when `tests/` does not exist.
- Exits `2` only if `<project-dir>` does not exist or is not a directory.

```bash
keel unlock my-project
```

## Configuration Reference

Precedence on a fresh run (highest to lowest):

1. CLI flags
2. Environment variables (`KEEL_*`)
3. Project config file (`<project-dir>/.keel.json`, optional)
4. Built-in defaults

`.keel.json` uses strict `snake_case` decoding (`DisallowUnknownFields`). Unknown keys or invalid values fail fast in preflight with exit code `2`. The `resume` option is CLI/env only and is rejected if placed in `.keel.json`.

| CLI Flag | Environment Variable | `.keel.json` Key | Type | Default | Allowed / Rules |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `--level` | `KEEL_LEVEL` | `level` | int | `0` | `0` (dev only) or `1` (dev + verify/fix). |
| `--spec-iters` | `KEEL_SPEC_ITERS` | `spec_iters` | int | `3` | Integer `1..5`. Max spec verify-and-fix iterations. |
| `--max-retries` | `KEEL_MAX_RETRIES` | `max_retries` | int | `2` | Integer `0..5`. Retries per failed gate, schema error, crash, or timeout. |
| `--step-timeout` | `KEEL_STEP_TIMEOUT` | `step_timeout` | duration | `15m` | Go duration `> 0s` (e.g. `10m`, `30s`). Outer `agy` kill timeout is `step_timeout + 15s`. |
| `--resume` | `KEEL_RESUME` | *(disallowed)* | bool | `false` | Resume from `.workflow/state.json`. |
| `--agy-bin` | `KEEL_AGY_BIN` | `agy_bin` | string | `agy` | Executable name on `PATH` or absolute path. |
| `--effort-audit` | `KEEL_EFFORT_AUDIT` | `effort_audit` | string | `high` | `none`, `low`, `medium`, `high`, `xhigh`, `max` (Stages 1-4, 8b). |
| `--effort-build` | `KEEL_EFFORT_BUILD` | `effort_build` | string | `medium` | `none`, `low`, `medium`, `high`, `xhigh`, `max` (Stages 5, 6, 8a, 8c). |
| `--model-audit` | `KEEL_MODEL_AUDIT` | `model_audit` | string | `""` | Optional `--model` ID for audit/planning stages. |
| `--model-build` | `KEEL_MODEL_BUILD` | `model_build` | string | `""` | Optional `--model` ID for build/test/fix stages. |
| `--agy-no-server` | `KEEL_AGY_NO_SERVER` | `agy_no_server` | bool | `true` | Pass `--no-server` to `agy` for process-group isolation. |
| `--agy-sandbox` | `KEEL_AGY_SANDBOX` | `agy_sandbox` | bool | `true` | Pass `--sandbox` to `agy` during write stages. |
| `--allow-dirty-spec` | `KEEL_ALLOW_DIRTY_SPEC` | `allow_dirty_spec` | bool | `false` | Continue past Stage 1 even if `spec-audit-final.json` reports blockers. |
| `--prompts-dir` | `KEEL_PROMPTS_DIR` | `prompts_dir` | string | `""` | Directory containing override `.tmpl` files. |
| `--now` | `KEEL_NOW` | `now` | string | `""` | RFC3339 UTC timestamp override for `state.json` and Git commit dates. |

Example `.keel.json`:

```json
{
  "level": 1,
  "spec_iters": 3,
  "max_retries": 2,
  "step_timeout": "15m",
  "effort_audit": "high",
  "effort_build": "medium",
  "agy_no_server": true,
  "agy_sandbox": true
}
```

### Environment Variables (`.env.example`)

All 15 `KEEL_*` environment variables are optional and documented with their defaults in [.env.example](.env.example). Keel reads them directly from the process environment and does not auto-load `.env` files. To use a local env file:

```bash
cp .env.example .env
# Edit .env and uncomment any variables you want to override.
set -a && source .env && set +a
keel run my-project
```

## Custom Prompt Overrides

Keel embeds 10 Go `text/template` files. Pass `--prompts-dir <dir>` to override any subset of them; missing files fall back to the embedded defaults. Template syntax is validated during preflight (exit `2` on error).

Template filenames:
- `spec_audit.tmpl`
- `spec_fix.tmpl`
- `architecture.tmpl`
- `planning.tmpl`
- `rules.tmpl`
- `milestone_0.tmpl`
- `test_milestone.tmpl`
- `dev_milestone.tmpl`
- `level1_verify.tmpl`
- `level1_fix.tmpl`

Exposed template context fields: `.ProjectName`, `.Stage`, `.Iteration`, `.Milestone` (`.ID`, `.Tag`, `.Title`, `.CommitSummary`), `.PrevCommitSHA`, `.DiffPath`, `.ReportPath`, `.RetryAttempt`, `.RetryDiagnostics`, `.FullLogPath`.

Rendered prompts are strictly capped at 32 KiB UTF-8, with inline `.RetryDiagnostics` truncated to at most 16 KiB on a valid UTF-8 boundary.

## Generated Repository Layout

Committed artifacts created inside `<project-dir>`:

| Path | Description |
| :--- | :--- |
| `spec.md` | Initial and refined project specification. |
| `architecture.md` | System design, paths, public signatures, and test conventions. |
| `plan.md` | Developer milestone plan (`## m0:` .. `## mN:`). |
| `tests-plan.md` | Test milestone plan (`## m1:` .. `## mN:`). |
| `milestones.json` | Machine-readable commands and milestone manifest. |
| `RULES.md` | Canonical mandatory base rules plus project-specific rules. |
| `dev-log.md` | Append-only summary log for `m0`, dev milestones, and Level 1 fixes. |
| `tests-log.md` | Append-only summary log for test milestones `m1..mN`. |
| `tests/` | Upfront test suite (locked during Stage 8, unlocked at finish). |

Untracked local files (automatically added to `.gitignore` and `.git/info/exclude`):

| Path | Description |
| :--- | :--- |
| `.keel.json` | Optional user config file. |
| `.workflow/run.lock` | Exclusive `flock` lock file. |
| `.workflow/state.json` | Atomic forward-cursor checkpoint file. |
| `.workflow/schemas/*.json` | Materialized JSON schemas for `agy --json-schema`. |
| `.workflow/reports/` | Saved audit reports (`spec-audit-*.json`, `verify-mK.json`) and patches (`diff-mK.patch`). |
| `.workflow/logs/` | Full stdout/stderr logs (including per-retry logs) and `agy --log-file` diagnostics. |

## Exit Codes

| Exit Code | Meaning |
| :--- | :--- |
| `0` | Pipeline completed cleanly (or `--resume` on an already completed run). |
| `1` | Unexpected internal, OS, I/O, prompt-budget (> 32 KiB), or unrecoverable Git error (or malformed `state.json` in `status`). |
| `2` | Preflight/CLI/config validation failure, lock contention, resume mismatch, or missing required file/report. |
| `3` | `agy` authentication failure or quota/rate-limit exhaustion (halts immediately, resumable). |
| `4` | `spec-audit-final.json` still has blockers and `--allow-dirty-spec=false`. |
| `5` | Structured JSON or schema validation failure after exhausting `--max-retries`. |
| `6` | Post-session gate failure (paths, tampering, long dash, build/lint/test, leftover artifacts, red-test check, empty diff) or Stage 9 `finalize` failure. |
| `7` | Subprocess timeout (`--step-timeout`) after exhausting `--max-retries`. |
| `8` | Generic non-auth `agy` crash after exhausting `--max-retries`. |
| `130` / `143` | Interrupted by `SIGINT` / `SIGTERM` (`tests/` unlocked, state persisted as `interrupted`). |

## Development & Testing

Keel uses only the Go 1.23+ standard library (zero third-party dependencies, no CGO). Tests run against deterministic mock `agy` binaries in isolated `t.TempDir()` workspaces with `GIT_CONFIG_GLOBAL=/dev/null`.

```bash
go build ./cmd/keel
go vet ./...
go test -run=^$ ./tests/...
go test -v -race ./tests/...
```

## Documentation

All project docs are written for human contributors and maintainers while remaining precise technical references for future LLM sessions:

- [docs/spec.md](docs/spec.md) - Full product specification, stage contracts, JSON schemas, invariants, and acceptance criteria.
- [docs/architecture.md](docs/architecture.md) - Package layout, public API signatures, state machine transitions, and subsystem design.
- [docs/plan.md](docs/plan.md) - Completed milestone roadmap (`m0` through `m8`) and verification commands.
- [docs/tests-plan.md](docs/tests-plan.md) - Test suite coverage map across all milestones.
- [RULES.md](RULES.md) - Repository engineering conventions, invariants, and guidelines for human and AI contributors.
- [.env.example](.env.example) - Commented template of all optional `KEEL_*` environment variables and their defaults.

## AI-Assisted Workflow

Keel was built using an AI-assisted, spec-driven workflow: the specification, architecture contract, milestone plans, upfront tests, and milestone implementations were developed iteratively across isolated sessions with strict deterministic verification gates and human direction and review.

## Contributing

Contributions are warmly welcomed! Whether you are fixing a bug, sharpening documentation, improving edge-case handling, or proposing a new feature, please feel free to open an issue or pull request.

Before submitting a PR:

1. Read [RULES.md](RULES.md) and [docs/architecture.md](docs/architecture.md) for repo conventions and public API stability.
2. Keep changes focused, standard-library only (Go 1.23+), and free of long dashes (`U+2014`, `U+2013`).
3. Run `go vet ./...` and `go test -race ./tests/...` and note any relevant test results in your PR description.
4. Keep documentation in sync when CLI flags, schemas, exit codes, or invariants change.
