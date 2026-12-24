# Keel (`agy` Orchestrator) Specification (v0.2.0)

## 1. Overview & Observable Goals

`keel` is a single-binary Go CLI orchestrator that automates an unattended, spec-driven, multi-session AI software development pipeline using the Antigravity CLI (`agy`). A human provides a project directory containing an initial `spec.md`; `keel` then drives isolated, fresh-context `agy` sessions through iterative spec verification, architecture authoring, milestone planning, deterministic rules generation, upfront test generation (Option A), test directory locking, interleaved milestone implementation and optional verification (Level 1), append-only human/LLM documentation logs, and granular Git checkpoints.

### Measurable Success Criteria
- Every LLM phase and milestone executes in a brand-new `agy` process with zero shared conversation history.
- Every document creation, spec iteration, test milestone, dev milestone, and Level 1 fix produces an atomic Git commit with conventional commit tags and milestone subtags (total subject line <= 72 characters).
- Deterministic post-session gates enforce stage-scoped file boundaries, `tests/` and governance file immutability, zero long dashes (U+2014, U+2013), compilation/linting, and cumulative test execution before any commit is created.
- Separate append-only logs (`dev-log.md` and `tests-log.md`) are written exclusively by `keel` after all gates pass, giving humans and downstream LLM sessions an accurate chronological map of what each milestone built.
- Any interrupted or failed run can be resumed cleanly from the last committed checkpoint via `--resume` without duplicating log entries, losing `.keel.json`, wiping manual commits, or leaving `tests/` permanently read-only.

---

## 2. Configuration, Inputs & Precedence

### Precedence Order
1. CLI flags (highest priority)
2. Environment variables (prefixed with `KEEL_`)
3. Project config file (`.keel.json` in `<project-dir>`, optional)
4. Built-in defaults (lowest priority)

### CLI Invocation
```text
keel run [flags] <project-dir>
keel status [--json] <project-dir>
keel unlock <project-dir>
```

### Subcommand Contracts
- `keel run [flags] <project-dir>`: Acquires exclusive non-blocking `flock` on `<project-dir>/.workflow/run.lock` and executes or resumes the pipeline.
- `keel status [--json] <project-dir>`: Read-only; never acquires `run.lock` or modifies files. Reads `.workflow/state.json` and reports `status`, `stage`, `milestone_index`, `substep`, `level`, `last_commit_sha`, `tests_locked` (reflecting both state and actual `tests/` permissions), and `updated_at`. Prints human-readable key-value lines by default or JSON with `--json`. Exits `0` if valid, `2` if `<project-dir>` or `.workflow/state.json` does not exist, or `1` if state JSON is malformed.
- `keel unlock <project-dir>`: Idempotently restores owner write permissions (`u+w`, top-down directories then files) on `<project-dir>/tests/` if `tests/` exists. Prints a notice and exits `0` if `tests/` does not exist. Exits `2` only if `<project-dir>` does not exist or is not a directory.

### Configuration Schema (CLI Flags, Env Vars, and `.keel.json`)

`.keel.json` uses `snake_case` keys matching the table below and rejects unknown fields (`DisallowUnknownFields`). Invalid keys or values fail fast in preflight with exit code `2`.

| CLI Flag | Env Var | `.keel.json` Key | Type | Default | Validation / Coercion Rules |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `<project-dir>` | - | - | string (path) | (required) | Must exist and be a directory; must contain readable non-empty `spec.md` free of long dashes on fresh run. |
| `--level` | `KEEL_LEVEL` | `level` | int | `0` | Must be `0` or `1`. |
| `--spec-iters` | `KEEL_SPEC_ITERS` | `spec_iters` | int | `3` | Integer in range `1..5`. Max spec verify-and-fix iterations. |
| `--max-retries` | `KEEL_MAX_RETRIES` | `max_retries` | int | `2` | Integer in range `0..5`. Max retries per failed stage/milestone gate, schema error, or timeout. |
| `--step-timeout` | `KEEL_STEP_TIMEOUT` | `step_timeout` | duration | `15m` | Go duration string (`> 0s`). Passed to `agy --print-timeout`; Go outer process-group kill timeout is `step_timeout + 15s`. Also caps build/lint/test commands. |
| `--resume` | `KEEL_RESUME` | - | bool | `false` | Resumes from `.workflow/state.json` (CLI/env only; not valid in `.keel.json`). |
| `--agy-bin` | `KEEL_AGY_BIN` | `agy_bin` | string | `agy` | Executable name on `$PATH` or absolute path (supports mock binaries in tests). |
| `--effort-audit` | `KEEL_EFFORT_AUDIT` | `effort_audit` | string | `high` | Allowed: `none`, `low`, `medium`, `high`, `xhigh`, `max`. Used for Stages 1-4 and Stage 8b audits. |
| `--effort-build` | `KEEL_EFFORT_BUILD` | `effort_build` | string | `medium` | Allowed: `none`, `low`, `medium`, `high`, `xhigh`, `max`. Used for Stages 5, 6, 8a, and 8c. |
| `--model-audit` | `KEEL_MODEL_AUDIT` | `model_audit` | string | `""` | Optional model ID passed to `agy --model` for audit/planning stages. Omitted if empty. |
| `--model-build` | `KEEL_MODEL_BUILD` | `model_build` | string | `""` | Optional model ID passed to `agy --model` for build/test/fix stages. Omitted if empty. |
| `--agy-no-server` | `KEEL_AGY_NO_SERVER` | `agy_no_server` | bool | `true` | Passes `--no-server` to `agy` for embedded process-group isolation. |
| `--agy-sandbox` | `KEEL_AGY_SANDBOX` | `agy_sandbox` | bool | `true` | Passes `--sandbox` to `agy` during write stages. |
| `--allow-dirty-spec` | `KEEL_ALLOW_DIRTY_SPEC` | `allow_dirty_spec` | bool | `false` | If `false`, pipeline halts when post-final-iteration spec audit still reports blockers. |
| `--prompts-dir` | `KEEL_PROMPTS_DIR` | `prompts_dir` | string | `""` | Optional directory overriding embedded Go `text/template` prompt files. |
| `--now` | `KEEL_NOW` | `now` | string | `""` | Optional RFC3339 UTC timestamp override applied to `.workflow/state.json` `updated_at` and `GIT_AUTHOR_DATE` / `GIT_COMMITTER_DATE`. |

### Prompt Override Contract (`--prompts-dir`)
`keel` embeds default Go `text/template` files via `go:embed`. When `--prompts-dir` is set, any matching filename in that directory overrides the embedded template; absent files fall back to embedded defaults. Invalid template syntax fails fast in preflight (exit code `2`).
- Template filenames: `spec_audit.tmpl`, `spec_fix.tmpl`, `architecture.tmpl`, `planning.tmpl`, `rules.tmpl`, `milestone_0.tmpl`, `test_milestone.tmpl`, `dev_milestone.tmpl`, `level1_verify.tmpl`, `level1_fix.tmpl`.
- Exposed template context fields: `.ProjectName`, `.Stage`, `.Iteration`, `.Milestone` (`ID`, `Tag`, `Title`, `CommitSummary`), `.PrevCommitSHA`, `.DiffPath`, `.ReportPath`, `.RetryAttempt`, `.RetryDiagnostics`, `.FullLogPath`.

### Repository Artifact Layout (Target Project)

Committed project files:
- `spec.md`: Initial human-provided specification, refined during the Spec Loop.
- `architecture.md`: System design, module paths, test layout, and exact public signatures required for Option A.
- `plan.md`: Developer milestone plan (`## m0:` setup + stubs, `## m1:`..`## mN:` implementation).
- `tests-plan.md`: Test-writer milestone plan (`## m1:`..`## mN:`, matching `plan.md` milestone IDs 1-to-1).
- `milestones.json`: Machine-readable milestone manifest conforming to `milestones.schema.json`.
- `RULES.md`: Deterministically assembled rules file (`## Mandatory Base Rules` + `## Project-Specific Rules`).
- `dev-log.md`: Append-only explanation log of Milestone 0, dev Milestones `m1..mN`, and Level 1 fixes.
- `tests-log.md`: Append-only explanation log of test Milestones `m1..mN`.
- `tests/`: Locked test suite directory.

Untracked orchestrator files (idempotently added to `.gitignore` in Stage 0):
- `.keel.json`: Optional user-provided project config file.
- `.workflow/run.lock`: Exclusive `flock` file preventing concurrent `keel run` invocations.
- `.workflow/state.json`: Atomic checkpoint file tracking pipeline progress.
- `.workflow/reports/spec-audit-<1..N>.json` and `spec-audit-final.json`: Saved spec audit reports.
- `.workflow/reports/diff-<tag>.patch`: Full milestone diff generated by `keel` for Stage 8b Level 1 verification.
- `.workflow/reports/verify-<tag>.json`: Saved Level 1 milestone verification reports.
- `.workflow/logs/<step>.log`: Full stdout/stderr capture per `agy` and shell command execution.
- `.workflow/logs/<step>.agy.log`: Internal CLI diagnostics written via `agy --log-file`.

---

## 3. Pipeline Stages, Contracts & Data Schemas

### 3.1 Stage Flow

| Order | Stage ID | Session Role & Mode | Allowed Mutated Paths (LLM) | Output / Action | Commit Message Format |
| :--- | :--- | :--- | :--- | :--- | :--- |
| 0 | `init` | Orchestrator (no LLM) | N/A | Preflight checks (binaries, Git identity, `spec.md` non-empty and dash-free, no parent-repo leakage), acquire `run.lock`, `git init` if `<project-dir>/.git` absent, add `.workflow/` and `.keel.json` to `.gitignore`, commit seed `spec.md` and `.gitignore`. | `chore(init): add initial spec` |
| 1 | `spec_loop` | Alternating fresh sessions: Read-Only Verifier (`--mode plan`) and Spec Fixer (`--mode auto`) | Verifier: none. Fixer: `spec.md` only. | Loop `i = 1..spec_iters`: audit `spec.md` -> save `spec-audit-<i>.json`. If `len(blockers) == 0`, break. Otherwise fix `spec.md` from report -> verify non-empty diff, path gate, no long dashes -> commit. After iteration `spec_iters`, run one final read-only audit (`spec-audit-final.json`); halt (exit `4`) if `len(blockers) > 0` and `--allow-dirty-spec=false`. | `docs(spec): apply audit iteration <i>` |
| 2 | `architecture` | Fresh Architect session (`--mode auto`) | `architecture.md` only. | Reads `spec.md`; writes `architecture.md` with explicit file paths, types, public signatures, test framework setup for `m0`, and `tests/` discovery conventions. Verify non-empty diff, path gate, no long dashes. | `docs(arch): add system architecture` |
| 3 | `planning` | Fresh Planner session (`--mode auto`) | `plan.md`, `tests-plan.md`, `milestones.json` only. | Reads `spec.md` + `architecture.md`; writes `plan.md`, `tests-plan.md`, and `milestones.json`. Validate `milestones.json` schema, heading parity (`^## m0:` + `^## m<id>:` in `plan.md`; `^## m<id>:` in `tests-plan.md`), no long dashes. Record `milestones_sha256` in state. | `docs(plan): add build and test plans` |
| 4 | `rules` | Fresh Rules session (`--mode plan`, JSON schema) + Orchestrator write | Verifier/LLM: none. Orchestrator writes `RULES.md`. | Reads `spec.md`, `architecture.md`, `plan.md`; returns `rules_doc.schema.json` JSON. Validate JSON + zero long dashes in memory; orchestrator deterministically writes `RULES.md` (`## Mandatory Base Rules` + `## Project-Specific Rules`). | `docs(rules): add project llm rules` |
| 5 | `milestone_0` | Fresh Dev session (`--mode auto`) | Any path EXCEPT governance docs (`spec.md`, `architecture.md`, `plan.md`, `tests-plan.md`, `milestones.json`, `RULES.md`, `dev-log.md`, `tests-log.md`, `.keel.json`, `.workflow/**`). | Builds Milestone 0 (project setup, `.gitignore` for build artifacts, all test framework dependencies, `tests/` directory, linter config, and compilable public stubs per `architecture.md`). Returns `milestone_report` JSON. Gate: path gate, `milestone_report` dash check, `build_cmd` exit `0`, `lint_cmd` exit `0` (if non-empty), staged-file dash check, non-empty diff. Orchestrator appends to `dev-log.md`. | `chore(m0): initialize project setup and stubs` |
| 6 | `test_milestones` | Fresh Test-Writer session (`--mode auto`) per `mK` (`1..N`) | New files under `tests/` only; MUST NOT modify or delete files from prior commits (`m1..m(K-1)`) or touch any path outside `tests/`. | Writes tests for `mK` per `tests-plan.md`, `architecture.md`, `spec.md`, `RULES.md`, and read-only `tests-log.md`. Returns `milestone_report` JSON. Gate: path gate, at least 1 new non-empty file under `tests/`, `milestone_report` dash check, `test_compile_cmd` exit `0`, `mK`'s `test_cmd` fails red cleanly (exit `1..125`, excluding `5` when `pytest`), staged-file dash check. Orchestrator appends to `tests-log.md`. | `test(mK): add tests for <commit_summary>` |
| 7 | `lock_tests` | Orchestrator (no LLM) | N/A | Records `tests_lock_sha` and initial `prev_milestone_sha = tests_lock_sha` in `.workflow/state.json`. Recursively removes write bits on `tests/` (`a-w`). | *(no commit)* |
| 8 | `implementation_loop` | Interleaved per-milestone loop for `k = 1..N`: `8a` Dev (`--mode auto`), then if `--level 1`: `8b` Verify (`--mode plan`) and conditional `8c` Fix (`--mode auto`) | `8a` and `8c`: any path EXCEPT immutable governance set (`spec.md`, `architecture.md`, `plan.md`, `tests-plan.md`, `milestones.json`, `RULES.md`, `dev-log.md`, `tests-log.md`, `tests/**`, `.keel.json`, `.workflow/**`). `8b`: none. | **`8a` (`dev_mK`):** Implements `mK` -> returns `milestone_report` -> dev gate (governance + `tests/` untouched vs `tests_lock_sha`, `milestone_report` dash check, `build_cmd` exit `0`, `lint_cmd` exit `0`, cumulative `test_cmd` for `m1..mK` all exit `0`, staged dash check, non-empty diff) -> append to `dev-log.md` -> commit `feat(mK): <commit_summary>`.<br>**`8b` (`verify_mK`, Level 1 only):** `keel` writes `git diff <prev_milestone_sha>..HEAD` to `.workflow/reports/diff-mK.patch`; fresh `--mode plan` session inspects range + patch against `spec.md`, `architecture.md`, `RULES.md` -> saves `verify-mK.json` -> assert clean tree. Strictly one verify pass.<br>**`8c` (`fix_mK`, Level 1 only if `len(blockers) > 0`):** Strictly at most one fix pass (bounded by `max_retries`). Fresh `--mode auto` fixer resolves blockers -> returns `milestone_report` -> full dev gate -> append fix entry to `dev-log.md` -> commit `fix(mK): resolve verification findings`.<br>After `mK` finishes (`8a` in Level 0, `8b`/`8c` in Level 1), update `prev_milestone_sha = HEAD`. | `feat(mK): <commit_summary>`<br><br>`fix(mK): resolve verification findings` |
| 9 | `finalize` | Orchestrator (no LLM) | N/A | Verifies `milestones_sha256`, runs `full_test_cmd` and `lint_cmd` (if non-empty). On pass: unlocks `tests/` (`u+w` top-down), marks `.workflow/state.json` `status = "completed"`. On failure: unlocks `tests/`, marks `status = "failed"`, exits `6`. | *(no commit)* |

### 3.2 Mandatory Immutable Rules in `RULES.md`

In Stage 4, `keel` deterministically writes `RULES.md` by placing this exact canonical header block first, followed by `## Project-Specific Rules` rendered from the Stage 4 JSON output:

```markdown
# Project LLM Rules

## Mandatory Base Rules
1. The developer LLM must never create, modify, rename, or delete any file inside `tests/` or any governance document (`spec.md`, `architecture.md`, `plan.md`, `tests-plan.md`, `milestones.json`, `RULES.md`).
2. Write the least amount of comments possible; every variable, function, constant, and type name must be self-explanatory.
3. Never use long dashes (em-dash U+2014 or en-dash U+2013) anywhere in code, documentation, comments, or reports. Use standard ASCII hyphens (`-`) only.
4. Neither LLM may directly edit `dev-log.md` or `tests-log.md`; milestone explanations must be returned only via the structured JSON response so `keel` can append them safely.
```

### 3.3 Append-Only Explanation Logs (`dev-log.md` and `tests-log.md`)

- `dev-log.md` receives one appended section per Milestone 0, each dev Milestone `m1..mN`, and each Level 1 fix that executes.
- `tests-log.md` receives one appended section per test Milestone `m1..mN`.
- Only `keel` writes to these files, strictly *after* all gates (including in-memory long-dash validation of `milestone_report`) pass and immediately before `git commit`. Failed retries never write to either file.
- Markdown logs intentionally omit wall-clock timestamps to keep diffs deterministic.
- Standard appended section format:
```markdown
## <Tag>: <Title>

- **Role:** <dev | test | level1-fix>
- **Summary:** <concise 2-4 sentence architectural explanation of what was built>
- **Key Files:**
  - `<path>`: <responsibility>
- **Contracts & Decisions:**
  - <key invariant, edge case handled, or test coverage point>
```

### 3.4 Required JSON Schemas

All `agy` structured responses use `--output-format json --json-schema <schema-file-path>` and are validated strictly (`additionalProperties: false`) by `keel`:

1. **`audit_report.schema.json`** (Stage 1 spec audits and Stage 8b Level 1 diff verification):
   - Required fields: `status` (`"pass" | "fail"`), `blockers` (array), `nits` (array of strings).
   - Each blocker requires: `id` (string, `minLength: 1`), `category` (`"contradiction" | "ambiguity" | "missing_failure_mode" | "non_determinism" | "scope_creep" | "spec_drift" | "security"`), `location` (string, `minLength: 1`), `issue` (string, `minLength: 1`), `required_fix` (string, `minLength: 1`).
   - Decision rule: `len(blockers) == 0` is the sole pass condition regardless of `status`.

2. **`milestones.schema.json`** (Stage 3 `milestones.json`):
   - Required fields: `build_cmd` (string, `minLength: 1`), `lint_cmd` (string; empty string `""` explicitly skips the lint gate), `test_compile_cmd` (string, `minLength: 1`), `full_test_cmd` (string, `minLength: 1`), `milestones` (array, `minItems: 1`).
   - Each milestone requires: `id` (integer >= 1, strictly sequential `1..N`), `tag` (string matching `^m[0-9]+$` and equal to `m<id>`), `title` (string, `minLength: 1`), `test_cmd` (string, `minLength: 1`), `commit_summary` (string, `minLength: 3`, `maxLength: 45`, lowercase, no trailing period, no long dashes).

3. **`rules_doc.schema.json`** (Stage 4 project-specific rules):
   - Required fields: `project_rules` (array of non-empty strings, `minItems: 1`, `maxItems: 25`).

4. **`milestone_report.schema.json`** (Stages 5, 6, 8a, 8c):
   - Required fields: `summary` (string, `minLength: 1`), `key_files` (array of `{path, responsibility}`, both `minLength: 1`), `contracts_and_decisions` (array of non-empty strings, `minItems: 1`).

5. **`.workflow/state.json` schema** (`snake_case`, `DisallowUnknownFields`):
   ```json
   {
     "schema_version": 1,
     "status": "running | interrupted | failed | completed",
     "level": 0,
     "current_stage": "init | spec_loop | architecture | planning | rules | milestone_0 | test_milestones | lock_tests | implementation_loop | finalize",
     "spec_iter": 0,
     "current_milestone": 0,
     "substep": " | dev | verify | fix",
     "last_commit_sha": "",
     "tests_lock_sha": "",
     "prev_milestone_sha": "",
     "milestones_sha256": "",
     "tests_locked": false,
     "updated_at": "2026-12-24T00:00:00Z",
     "last_error": ""
   }
   ```

### 3.5 `agy` & Shell Subprocess Execution Contract

- **Base `agy` flags** (always executed with `cwd = <project-dir>`):
  - `-p <prompt>` (rendered prompt MUST be <= 32,768 bytes UTF-8; inline retry diagnostics truncated to <= 16,384 bytes on a valid UTF-8 boundary, pointing to `.workflow/logs/<step>.log` for full output)
  - `--disable-slash-commands`
  - `--effort <level>` (`--effort-audit` for Stages 1-4 and 8b; `--effort-build` for Stages 5, 6, 8a, 8c)
  - `--print-timeout <step-timeout>` formatted via Go `time.Duration.String()` (Go outer kill timeout = `step-timeout + 15s`)
  - `--log-file <project-dir>/.workflow/logs/<step>.agy.log`
  - `--no-server` (when `--agy-no-server=true`)
  - `--model <id>` (only when corresponding `--model-audit` or `--model-build` is non-empty)
  - Never pass `-c`, `--continue`, `-r`, `--conversation`, or `--resume`.
- **Mode flags:**
  - Read-only stages (Stage 1 audit, Stage 4 rules, Stage 8b Level 1 verify): `--mode plan`. After exit, `keel` asserts zero working-tree mutations outside `.workflow/`.
  - Write stages (Stage 1 fixer, Stages 2, 3, 5, 6, 8a, 8c): `--mode auto --dangerously-skip-permissions` plus `--sandbox` when `--agy-sandbox=true`.
- **JSON Output Extraction (`--output-format json`):**
  - `keel` parses `stdout` as JSON. If the top-level object contains a CLI wrapper field (`structured_output` or `result`), `keel` extracts that field (decoding it if serialized as a JSON string) and validates it against the stage's schema; otherwise `keel` validates the top-level JSON object directly. Any non-JSON output or schema mismatch triggers a schema validation failure (exit code `5` after retries).
- **Auth & Quota Classification:**
  - If `agy` exits non-zero and `stdout`/`stderr`/`.agy.log` (bounded tail) matches case-insensitive auth/quota indicators (`not logged in`, `authentication`, `unauthorized`, `http 401`, `quota`, `rate limit`, `http 429`, `usage limit`, `agy login`), `keel` immediately halts with exit code `3` without burning retries.
- **Project Commands (`milestones.json`):**
  - `build_cmd`, `lint_cmd`, `test_compile_cmd`, `full_test_cmd`, and `milestones[].test_cmd` execute via `/bin/sh -c <cmd>` with `cwd = <project-dir>`, `Setpgid: true`, and timeout = `step-timeout`.

---

## 4. Invariants & Bounded Resources

1. **Process-Group Isolation:** Every child process (`agy`, `git`, `/bin/sh`) starts in its own POSIX process group (`Setpgid: true`). On timeout or `SIGINT`/`SIGTERM`, `keel` signals `-pid` with `SIGTERM` followed by `SIGKILL` after a 5-second grace period.
2. **POSIX Unlock-Before-Git-Mutation & Guaranteed Cleanup:**
   - Locking `tests/` strips write bits recursively (`a-w`).
   - Unlocking `tests/` restores owner write bits (`u+w`) **top-down** (directories before files) so POSIX `unlink`/`rename`/`create` inside `tests/` never fail with `EACCES`.
   - `keel` MUST unlock `tests/` before ANY `git checkout`, `git reset --hard`, or `git clean`, and immediately re-lock `tests/` afterward when continuing Stages 8a/8c.
   - A `defer` block and `SIGINT`/`SIGTERM` handler guarantee `tests/` is unlocked on normal exit, error halt, or catchable signal (`keel unlock` covers `SIGKILL`).
3. **Dual-Layer Governance & `tests/` Immutability:** Because OS write bits do not block UID 0 (`root`), Git verification is always the authoritative barrier. After Stages 8a and 8c, `git diff --name-only <tests_lock_sha>` MUST NOT include `tests/` or any governance file (`spec.md`, `architecture.md`, `plan.md`, `tests-plan.md`, `milestones.json`, `RULES.md`, `dev-log.md`, `tests-log.md`), and `git ls-files --others --exclude-standard -- tests/` MUST be empty. Additionally, `milestones.json` SHA-256 is verified against `state.milestones_sha256` before every command execution.
4. **Git Repo Isolation & Unattended Commits:**
   - Preflight verifies `<project-dir>/.git` directly via `os.Stat` (never walking parent directories) and runs all Git commands with `GIT_DIR=<project-dir>/.git` and `GIT_WORK_TREE=<project-dir>`.
   - Preflight verifies `git config user.name` and `git config user.email` are set (failing with exit code `2` if missing).
   - Every `git commit` passes `-c commit.gpgsign=false --no-gpg-sign`, and sets `GIT_AUTHOR_DATE`/`GIT_COMMITTER_DATE` when `--now` is provided.
   - Empty diffs on write stages fail the gate rather than running an empty `git commit`.
5. **Long-Dash Scanner Invariant:**
   - Seed `spec.md` is scanned in preflight (exit code `2` on match).
   - All string fields in structured JSON (`milestones.json`, `rules_doc`, `milestone_report`) are scanned in memory *before* writing `RULES.md`, `dev-log.md`, or `tests-log.md`.
   - Before every commit, all staged non-binary files (`git diff --cached --name-only --diff-filter=ACMR`, skipping files with NUL bytes in first 8 KB) and the commit message are scanned for `U+2014` and `U+2013`. Any hit rejects the commit with exact `file:line`.
6. **Bounded Memory, Prompt Budget & Logs:** Full stdout/stderr streams write directly to `.workflow/logs/<step>.log`; RAM retention is capped at 16 KiB tail per command, and total rendered `agy -p` prompt size is strictly capped at 32 KiB.
7. **Atomic State & Concurrency Lock:** `.workflow/run.lock` enforces single-writer access via `flock(LOCK_EX | LOCK_NB)`. `.workflow/state.json` is written via `.workflow/state.json.tmp` + `fsync` + atomic `rename` immediately after each Git commit or halt.
8. **Deterministic Retry Policy:**
   - Every stage (1-6, 8a, 8b, 8c) allows at most `1 + max_retries` total `agy` attempts.
   - On authorized-file gate failures (build/lint/test failure, long dash, empty diff), `keel` reverts any unauthorized edits (unlocking/re-locking `tests/` if needed) and **preserves** authorized dirty files so the fresh retry session can fix them incrementally.
   - On timeout, schema validation failure, or read-only stage mutation, `keel` unlocks `tests/` (if locked), runs `git reset --hard <last_commit_sha>` + `git clean -fd -e .workflow/ -e .keel.json`, and re-locks `tests/` (if in Stage 8) before retrying from a clean state.

---

## 5. Failure Modes & Exit/Error Contracts

| Failure Scenario | Required Behavior | Exit Code |
| :--- | :--- | :--- |
| Unexpected internal, OS, I/O, prompt-budget (> 32 KiB), or unrecoverable Git error | Unlock `tests/` if locked, persist `status = "failed"` and `last_error` in `state.json` if initialized, print diagnostic. | `1` |
| Invalid CLI flags/config/`.keel.json`, missing `<project-dir>`, missing/empty/dash-containing `spec.md`, missing `agy`/`git` or Git identity, active `run.lock`, dirty repo on fresh run, or `HEAD != last_commit_sha` on `--resume` | Fail fast during preflight without modifying Git history or working files. | `2` |
| `agy` authentication failure or quota exhaustion | Unlock `tests/` if locked, save `status = "interrupted"` in `state.json`, log exact stderr, halt cleanly for later `--resume`. | `3` |
| Spec loop exhausts `spec_iters` and `spec-audit-final.json` has `len(blockers) > 0` (`--allow-dirty-spec=false`) | Keep all committed `docs(spec)` iterations and saved reports, mark `status = "failed"`, print blocker summary, halt before Stage 2. | `4` |
| Schema validation failure or invalid JSON from `agy` after exhausting `max_retries` | Reset uncommitted dirty files, unlock `tests/` if locked, mark `status = "failed"` in `state.json`, halt. | `5` |
| Post-session gate failure (path violation, `tests/` or governance edit, long dash, build/lint/test failure, test milestone green instead of red, empty diff) after exhausting `max_retries`, OR Stage 9 `finalize` test/lint failure | Unlock `tests/` if locked, leave diagnostic logs on disk, mark `status = "failed"` in `state.json`, halt. | `6` |
| Subprocess timeout (`--step-timeout`) after exhausting `max_retries` | Kill child process group, reset dirty state, unlock `tests/` if locked, mark `status = "failed"`, halt. | `7` |
| `SIGINT` / `SIGTERM` received during execution | Kill active child process group, unlock `tests/`, persist `status = "interrupted"` in `state.json`, release `run.lock`. | `130` / `143` |
| Stage 9 `finalize` passes `full_test_cmd` and `lint_cmd` | Unlock `tests/`, mark `status = "completed"` in `state.json`, print summary of commits and logs. | `0` |

### Resume Behavior (`--resume`)
1. Acquire `.workflow/run.lock` and read `.workflow/state.json`.
2. Verify `HEAD == state.last_commit_sha` strictly (fail fast with exit code `2` if mismatched so manual commits are never destroyed).
3. If `tests/` exists, restore `u+w` top-down before running `git reset --hard <last_commit_sha>` and `git clean -fd -e .workflow/ -e .keel.json`.
4. If `milestones_sha256` is recorded, verify `milestones.json` matches it.
5. If resuming inside Stage 8 (`implementation_loop`), re-apply `a-w` to `tests/`.
6. Continue from the next incomplete stage/milestone/substep without repeating committed steps or duplicating entries in `dev-log.md` / `tests-log.md`.

---

## 6. Acceptance Criteria

1. **Given** a project directory with a valid dash-free `spec.md` and a mock `agy` binary where Iteration 1 audit returns 1 blocker and Iteration 2 audit returns 0 blockers, **when** `keel run --level 0 <dir>` runs, **then** Stage 1 exits early after Iteration 2, commits `docs(spec): apply audit iteration 1`, and proceeds to Stage 2.
2. **Given** a mock `agy` binary whose spec audit returns 1 blocker on all 3 iterations and on `spec-audit-final.json`, **when** `keel run <dir>` runs with defaults, **then** `keel` exits with code `4`, creates no `architecture.md`, and preserves all 3 `docs(spec)` commits and reports.
3. **Given** a 2-milestone Option A run where `tests/` is locked (`a-w`) at Stage 7, **when** the `m1` dev session modifies a file in `tests/` or edits `milestones.json`, **then** `keel` detects the violation against `tests_lock_sha`, restores `u+w` on `tests/` before reverting via Git (no `EACCES`), re-locks `tests/`, and retries with bounded diagnostics rather than committing.
4. **Given** a `m2` dev session that passes `m2` tests but breaks an `m1` test, **when** the `m2` gate runs, **then** cumulative execution (`m1` and `m2`) fails the gate, preserves authorized dirty files, and triggers a fresh retry session.
5. **Given** a seed `spec.md` containing U+2014, **when** `keel run <dir>` executes, **then** preflight fails fast with exit code `2` before `git init`; and **given** a `milestone_report` JSON containing U+2013 during `m1`, **then** the in-memory gate rejects the attempt before touching `dev-log.md`.
6. **Given** a successful `--level 0` run across 2 milestones, **when** `keel` exits `0`, **then** `tests/` is writable, `dev-log.md` contains ordered sections for `m0`, `m1`, `m2`, `tests-log.md` contains ordered sections for `m1`, `m2`, `RULES.md` begins with the exact canonical `## Mandatory Base Rules` block, and Git history contains all tagged commits (`chore(init)`, `docs(spec)`, `docs(arch)`, `docs(plan)`, `docs(rules)`, `chore(m0)`, `test(m1)`, `test(m2)`, `feat(m1)`, `feat(m2)`).
7. **Given** a `--level 1` run across 2 milestones where `verify_m1` returns 1 blocker and `verify_m2` returns 0 blockers, **when** execution completes, **then** `verify_m1` ran immediately after `feat(m1)` using `tests_lock_sha..HEAD` written to `.workflow/reports/diff-m1.patch` (never inlined in argv), `fix(m1): resolve verification findings` was committed before `dev_m2` started, `verify_m2` used `fix(m1)..HEAD`, and no `fix(m2)` commit was created.
8. **Given** a run terminated by `SIGTERM` mid-way through `m2` in a directory containing `.keel.json`, **when** `keel run --resume <dir>` runs, **then** `tests/` was left writable after `SIGTERM`, `.keel.json` survives cleanup, `m2` finishes cleanly without duplicate log entries; and if a manual commit was made before `--resume`, `keel` refuses with exit code `2`.
9. **Given** a dev milestone emitting 512 KB of stderr on failure, **when** `keel` constructs the retry prompt, **then** the rendered `-p` argv stays strictly <= 32 KiB (no `E2BIG`), references `.workflow/logs/<step>.log`, and every `agy` invocation passes `--disable-slash-commands`, `--no-server`, `--print-timeout`, and `--log-file`.
10. **Given** an active `keel run <dir>` process holding `.workflow/run.lock`, **when** a second `keel run <dir>` is started concurrently, **then** the second process fails fast with exit code `2` while `keel status <dir>` still succeeds with exit code `0`.

---

## 7. What Not to Build (Explicit Out-of-Scope)

- No web UI, HTTP server, daemon, background service, or database (SQLite/Postgres).
- No direct LLM HTTP API clients or SDK integrations; all model calls go strictly through the `agy` CLI subprocess.
- No parallel milestone execution; milestones execute strictly sequentially to preserve linear Git history and cumulative test invariants.
- No comment-ratio or AST comment-counting linter inside `keel` (comment minimalism is guided via `RULES.md` only).
- No automatic pushing to remote Git repositories (`git push`), PR creation, or CI/CD triggers.
- No interactive TUI menus or interactive prompts during `keel run`; all commands are strictly non-interactive.
- No Windows-specific ACL or process-job implementation in v0.2.0 (Linux/POSIX process groups, `flock`, and permissions only).
