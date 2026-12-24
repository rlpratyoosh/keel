# AutoFlow (agy-orchestrator) Specification (v0.1.0)

## 1. Overview & Observable Goals

`autoflow` is a single-binary Go CLI orchestrator that automates an unattended, spec-driven, multi-session AI software development pipeline using the Antigravity CLI (`agy`). A human provides a project directory containing an initial `spec.md`; `autoflow` then drives isolated, fresh-context `agy` sessions through iterative spec verification, architecture authoring, milestone planning, upfront test generation (Option A), test directory locking, milestone implementation, optional per-milestone verification (Level 1), append-only human/LLM documentation logs, and granular Git checkpoints.

### Measurable Success Criteria
- Every LLM phase and milestone executes in a brand-new `agy` process with zero shared conversation history.
- Every document creation, spec iteration, test milestone, dev milestone, and Level 1 fix produces an atomic Git commit with conventional commit tags and milestone subtags.
- Deterministic post-session gates enforce `tests/` immutability, zero long dashes (U+2014, U+2013), compilation/linting, and cumulative test execution before any commit is created.
- Separate append-only logs (`dev-log.md` and `tests-log.md`) are maintained exclusively by the orchestrator so humans and downstream LLM sessions have an accurate chronological map of what each milestone built.
- Any interrupted or failed run can be resumed cleanly from the last committed checkpoint via `--resume` without duplicating log entries or leaving `tests/` permanently read-only.

---

## 2. Configuration, Inputs & Precedence

### Precedence Order
1. CLI flags (highest priority)
2. Environment variables (prefixed with `AUTOFLOW_`)
3. Project config file (`.autoflow.json` in target project directory, optional)
4. Built-in defaults (lowest priority)

### CLI Invocation
```text
autoflow run [flags] <project-dir>
autoflow status <project-dir>
autoflow unlock <project-dir>
```

### Configuration Schema

| Field / Flag | Env Var | Type | Required | Default | Validation / Coercion Rules |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `<project-dir>` | - | string (path) | Yes | - | Must exist and be a directory; must contain readable non-empty `spec.md` on fresh run. |
| `--level` | `AUTOFLOW_LEVEL` | int | No | `0` | Must be `0` or `1`. Any other value fails fast with exit code `2`. |
| `--spec-iters` | `AUTOFLOW_SPEC_ITERS` | int | No | `3` | Integer in range `1..5`. Max spec verify-and-fix iterations. |
| `--max-retries` | `AUTOFLOW_MAX_RETRIES` | int | No | `2` | Integer in range `0..5`. Max fix retries per failed test/dev milestone gate. |
| `--step-timeout` | `AUTOFLOW_STEP_TIMEOUT` | duration | No | `15m` | Go duration string (`> 0s`). Passed to `agy --print-timeout`; Go outer process-group kill timeout is `step-timeout + 15s`. Also caps build/lint/test commands. |
| `--resume` | `AUTOFLOW_RESUME` | bool | No | `false` | Resumes from `.workflow/state.json` after resetting uncommitted dirty files to last checkpoint. |
| `--agy-bin` | `AUTOFLOW_AGY_BIN` | string | No | `agy` | Executable name on `$PATH` or absolute path (supports mock binaries in tests). |
| `--effort-audit` | `AUTOFLOW_EFFORT_AUDIT` | string | No | `high` | Allowed: `none`, `low`, `medium`, `high`, `xhigh`, `max`. Passed to `agy --effort` for audits, architecture, planning, and rules. |
| `--effort-build` | `AUTOFLOW_EFFORT_BUILD` | string | No | `medium` | Allowed: `none`, `low`, `medium`, `high`, `xhigh`, `max`. Passed to `agy --effort` for M0, tests, dev milestones, and Level 1 fixes. |
| `--model-audit` | `AUTOFLOW_MODEL_AUDIT` | string | No | `""` | Optional model ID passed to `agy --model` for audits, architecture, planning, and rules. Omitted if empty. |
| `--model-build` | `AUTOFLOW_MODEL_BUILD` | string | No | `""` | Optional model ID passed to `agy --model` for M0, tests, dev milestones, and Level 1 fixes. Omitted if empty. |
| `--agy-no-server` | `AUTOFLOW_AGY_NO_SERVER` | bool | No | `true` | Passes `--no-server` to `agy` for strict embedded process-group isolation. |
| `--agy-sandbox` | `AUTOFLOW_AGY_SANDBOX` | bool | No | `true` | Passes `--sandbox` to `agy` during write stages. |
| `--allow-dirty-spec` | `AUTOFLOW_ALLOW_DIRTY_SPEC` | bool | No | `false` | If `false`, pipeline halts when spec audit still reports blockers after final iteration. |
| `--prompts-dir` | `AUTOFLOW_PROMPTS_DIR` | string | No | `""` | Optional directory overriding embedded prompt templates (`go:embed`). |
| `--now` | `AUTOFLOW_NOW` | string | No | `""` | Optional RFC3339 UTC timestamp override for deterministic state/log testing. |

### Repository Artifact Layout (Target Project)

Committed project files:
- `spec.md`: Initial human-provided specification, refined during the Spec Loop.
- `architecture.md`: System design, module paths, and exact public signatures required for Option A.
- `plan.md`: Developer milestone plan (`m0` setup + stubs, `m1..mN` implementation).
- `tests-plan.md`: Test-writer milestone plan (`m1..mN`, matching `plan.md` milestone IDs 1-to-1).
- `milestones.json`: Machine-readable milestone manifest conforming to `milestones.schema.json`.
- `RULES.md`: Immutable base rules merged with project-specific rules for both LLM roles.
- `dev-log.md`: Append-only explanation log of Milestone 0, dev Milestones `m1..mN`, and Level 1 fixes.
- `tests-log.md`: Append-only explanation log of test Milestones `m1..mN`.
- `tests/`: Locked test suite directory.

Untracked orchestrator state (automatically appended to `.gitignore`):
- `.workflow/state.json`: Atomic checkpoint file tracking current stage, milestone index, `tests_lock_sha`, and last committed SHA.
- `.workflow/reports/spec-audit-<1..N>.json`: Saved spec verification reports (plus `spec-audit-final.json` if max iterations run).
- `.workflow/reports/verify-<tag>.json`: Saved Level 1 milestone verification reports.
- `.workflow/logs/<step>.log`: Raw stdout/stderr capture per `agy` and shell command execution.
- `.workflow/logs/<step>.agy.log`: Internal CLI diagnostics written via `agy --log-file`.

---

## 3. Pipeline Stages, Contracts & Data Schemas

### 3.1 Stage Flow

| Order | Stage ID | Session Role & Mode | Output / Action | Commit Message Format |
| :--- | :--- | :--- | :--- | :--- |
| 0 | `init` | Orchestrator (no LLM) | Preflight checks, `git init` (if needed), add `.workflow/` to `.gitignore`, commit seed `spec.md`. | `chore(init): add initial spec` |
| 1 | `spec_loop` | Alternating fresh sessions: Read-Only Verifier (`--mode plan`) and Spec Fixer (`--mode auto`) | Loop `i = 1..spec_iters`: audit `spec.md` -> save report. If `len(blockers) == 0`, break. Otherwise fix `spec.md` from report -> gate -> commit. After iteration `spec_iters`, run one final read-only audit; halt if `len(blockers) > 0` and `--allow-dirty-spec=false`. | `docs(spec): apply audit iteration <i>` |
| 2 | `architecture` | Fresh Architect session (`--mode auto`) | Reads `spec.md`; writes `architecture.md` with explicit file paths, types, and public signatures. | `docs(arch): add system architecture` |
| 3 | `planning` | Fresh Planner session (`--mode auto`) | Reads `spec.md` + `architecture.md`; writes `plan.md`, `tests-plan.md`, and `milestones.json`. Orchestrator validates `milestones.json` schema and checks milestone ID parity before committing. | `docs(plan): add build and test plans` |
| 4 | `rules` | Fresh Rules session (`--mode auto`) + Orchestrator merge | Reads `spec.md`, `architecture.md`, `plan.md`; writes project-specific rules into `RULES.md`. Orchestrator prepends/verifies immutable base rules block. | `docs(rules): add project llm rules` |
| 5 | `milestone_0` | Fresh Dev session (`--mode auto`) | Builds Milestone 0 (project setup, build/lint config, and compilable public stubs per `architecture.md`). Returns structured `milestone_report`. Gate: `build_cmd`, `lint_cmd`, no long dashes. Orchestrator appends to `dev-log.md`. | `chore(m0): initialize project setup and stubs` |
| 6 | `test_milestones` | Fresh Test-Writer session (`--mode auto`) per `mK` (`1..N`) | Writes tests for `mK` per `tests-plan.md`, `architecture.md`, `spec.md`, `RULES.md`, and read-only `tests-log.md`. Returns `milestone_report`. Gate: `test_compile_cmd` exits `0`, `test_cmd` exits non-zero (expected red), only `tests/` modified, no long dashes. Orchestrator appends to `tests-log.md`. | `test(mK): add tests for <commit_summary>` |
| 7 | `lock_tests` | Orchestrator (no LLM) | Records `tests_lock_sha` (current `HEAD`) in `.workflow/state.json`. Removes write bits recursively on `tests/` (`a-w`). | *(no commit)* |
| 8 | `dev_milestones` | Fresh Dev session (`--mode auto`) per `mK` (`1..N`) | Implements `mK` per `plan.md`, `architecture.md`, `spec.md`, `RULES.md`, and read-only `dev-log.md` + `tests-log.md`. Returns `milestone_report`. Gate: `tests/` untouched, `dev-log.md`/`tests-log.md` untouched by LLM, `build_cmd` exits `0`, `lint_cmd` exits `0`, cumulative `test_cmd` for `m1..mK` all exit `0`, no long dashes. Orchestrator appends to `dev-log.md`. | `feat(mK): <commit_summary>` |
| 9 | `level1_verify` | Level 1 only (`--level 1`): Fresh Read-Only Verifier (`--mode plan`), plus conditional Fresh Fixer (`--mode auto`) per `mK` (`1..N`) | Verifier inspects `spec.md`, `architecture.md`, `RULES.md`, and `git diff <prev_milestone_sha>..HEAD` -> saves `.workflow/reports/verify-mK.json`. If `len(blockers) == 0`, skip fix. If `len(blockers) > 0`, run Fixer session -> run full dev gate -> append fix explanation to `dev-log.md`. | `fix(mK): resolve verification findings` |
| 10 | `finalize` | Orchestrator (no LLM) | Runs `full_test_cmd` and `lint_cmd`, restores write bits on `tests/`, marks `.workflow/state.json` status `completed`. | *(no commit)* |

### 3.2 Mandatory Immutable Rules in `RULES.md`

The orchestrator owns the top section of `RULES.md` (`## Mandatory Base Rules`) and validates its presence before committing Stage 4:
1. The developer LLM must never create, modify, rename, or delete any file inside `tests/`.
2. Write the least amount of comments possible; every variable, function, constant, and type name must be self-explanatory.
3. Never use long dashes (em-dash U+2014 or en-dash U+2013) anywhere in code, documentation, comments, or reports. Use standard ASCII hyphens (`-`) only.
4. Neither LLM may directly edit `dev-log.md` or `tests-log.md`; milestone explanations must be returned only via the structured JSON response so the orchestrator can append them safely.

### 3.3 Append-Only Explanation Logs (`dev-log.md` and `tests-log.md`)

- `dev-log.md` receives one appended section per Milestone 0, each dev Milestone `m1..mN`, and each Level 1 fix that executes.
- `tests-log.md` receives one appended section per test Milestone `m1..mN`.
- Only the Go orchestrator writes to these two files, immediately after all post-session gates pass and immediately before `git commit`. Failed retry attempts never write to either file.
- Standard appended Markdown section format:
```markdown
## <Tag>: <Title>

- **Role:** <dev | test | level1-fix>
- **Summary:** <concise 2-4 sentence architectural explanation of what was built>
- **Key Files:**
  - `<path>`: <responsibility>
- **Contracts & Decisions:**
  - <key invariant, edge case handled, or test coverage point>
```

### 3.4 Required JSON Schemas (Enforced via `agy --output-format json --json-schema`)

1. **`audit_report.schema.json`** (Spec audits and Level 1 milestone diff verification):
   - Required top-level fields: `status` (`"pass" | "fail"`), `blockers` (array), `nits` (array of strings).
   - Each blocker object requires: `id` (string), `category` (`"contradiction" | "ambiguity" | "missing_failure_mode" | "non_determinism" | "scope_creep" | "spec_drift" | "security"`), `location` (string), `issue` (string), `required_fix` (string).
   - `additionalProperties: false` on all objects.
   - Orchestrator decision rule: `len(blockers) == 0` is the sole pass condition regardless of `status`.

2. **`milestones.schema.json`** (Emitted in Stage 3):
   - Required top-level fields: `build_cmd` (string), `lint_cmd` (string), `test_compile_cmd` (string), `full_test_cmd` (string), `milestones` (non-empty array).
   - Each milestone object requires: `id` (integer >= 1, strictly sequential `1..N`), `tag` (string matching `^m[0-9]+$`, matching `m<id>`), `title` (string), `test_cmd` (string), `commit_summary` (string, max 72 chars, lowercase, no trailing period, no long dashes).
   - `additionalProperties: false`.

3. **`milestone_report.schema.json`** (Returned by M0, test milestones, dev milestones, and Level 1 fix sessions):
   - Required top-level fields: `summary` (non-empty string), `key_files` (array of `{path, responsibility}`), `contracts_and_decisions` (non-empty array of strings).
   - `additionalProperties: false`.

### 3.5 `agy` Subprocess Execution Contract

- Every `agy` call runs headless with working directory set to `<project-dir>` and base flags:
  - `-p <prompt>`
  - `--disable-slash-commands`
  - `--effort <level>` (`--effort-audit` for Stages 1-4 and Level 1 read-only audits; `--effort-build` for Stages 5, 6, 8, and Level 1 fixes)
  - `--print-timeout <step-timeout>` (Go outer process-group timeout set to `step-timeout + 15s`)
  - `--log-file <project-dir>/.workflow/logs/<step>.agy.log`
  - `--no-server` (when `--agy-no-server=true`)
  - `--model <id>` (only when corresponding `--model-audit` or `--model-build` flag is non-empty)
- Read-only stages (`spec_loop` audit, `level1_verify` audit) MUST pass `--mode plan`.
- Write stages MUST pass `--mode auto --dangerously-skip-permissions` and, when `--agy-sandbox=true`, `--sandbox`.
- Structured stages MUST pass `--output-format json --json-schema <schema-file-path>`.
- Never pass `-c`, `--continue`, `-r`, `--conversation`, or `--resume`.

---

## 4. Invariants & Bounded Resources

1. **Process-Group Isolation:** Every child process (`agy`, `git`, build/lint/test commands) is started in its own POSIX process group (`Setpgid: true`). On timeout (`step-timeout + 15s` for `agy`; `step-timeout` for shell commands) or cancellation (`SIGINT`/`SIGTERM`), the orchestrator terminates the entire process group (`-pid`), sending `SIGTERM` followed by `SIGKILL` after a 5-second grace period.
2. **Guaranteed Permission Cleanup:** Whenever `tests/` write bits are removed, a `defer` block and signal listener guarantee write permissions (`u+w`) are restored on normal exit, error halt, or `SIGINT`/`SIGTERM`. `autoflow unlock <project-dir>` provides a manual fallback if killed via `SIGKILL`.
3. **Dual-Layer `tests/` Immutability:** OS read-only bits act as a first barrier; the authoritative gate after every dev/fix session is Git verification:
   - `git diff --name-only <tests_lock_sha> -- tests/` MUST be empty.
   - `git ls-files --others --exclude-standard -- tests/` MUST be empty.
   - If violated, the orchestrator restores `tests/` from `<tests_lock_sha>`, deletes untracked files in `tests/`, and rejects the attempt.
4. **Long-Dash Scanner Invariant:** Before every commit, scan all staged text files (`git diff --cached --name-only --diff-filter=ACMR`, skipping files containing NUL bytes in the first 8 KB) and the commit message for Unicode code points `U+2014` and `U+2013`. Any occurrence fails the gate and reports exact `file:line`.
5. **Bounded Memory & Logs:** Subprocess stdout/stderr streams are written directly to `.workflow/logs/<step>.log` on disk and capped in RAM (maximum 256 KB tail retained in memory for retry prompts).
6. **Atomic State Writes:** `.workflow/state.json` is always written to `.workflow/state.json.tmp`, `fsync`ed, and atomically renamed into place immediately after each Git commit.
7. **Deterministic Retry Cap:** No milestone or fix step may exceed `1 + max_retries` total `agy` attempts. Retry prompts include only the bounded stderr/gate violation output from the previous failed attempt.

---

## 5. Failure Modes & Exit/Error Contracts

| Failure Scenario | Required Behavior | Exit Code |
| :--- | :--- | :--- |
| Invalid CLI flags, missing `<project-dir>`, missing/empty `spec.md`, or missing `agy`/`git` binary | Fail fast during preflight before creating or modifying any files or Git state. | `2` |
| Target directory is an existing Git repo with uncommitted tracked changes on fresh run (`--resume=false`) | Fail fast without modifying working tree. Instruct user to commit/stash or pass `--resume`. | `2` |
| `agy` authentication failure or quota exhaustion | Save current checkpoint in `.workflow/state.json`, restore `tests/` permissions if locked, log exact stderr, halt cleanly for later `--resume`. | `3` |
| Spec loop finishes `spec_iters` and final audit still has `len(blockers) > 0` (with `--allow-dirty-spec=false`) | Save final audit report, keep all committed spec iterations, print blocker summary, halt before Stage 2. | `4` |
| Schema validation failure on `agy` JSON output (`audit_report`, `milestones`, `milestone_report`) | Retry up to `max_retries` passing exact JSON validation error; if exhausted, halt and preserve state. | `5` |
| Post-session gate failure (`tests/` modified, log files edited by LLM, long dash found, `build_cmd`/`lint_cmd`/`test_cmd` failure, or test milestone passed green instead of red) | Revert unauthorized `tests/` or log edits, feed exact failure diagnostics into fresh retry session up to `max_retries`. If exhausted, unlock `tests/`, update `state.json`, and halt. | `6` |
| Subprocess timeout (`--step-timeout`) | Kill entire child process group, treat attempt as failed retry (or halt if retries exhausted), unlock `tests/`. | `7` |
| `SIGINT` / `SIGTERM` received during execution | Kill active child process group, restore `tests/` write bits, persist interrupted state in `.workflow/state.json`, exit cleanly. | `130` / `143` |
| Pipeline completes all stages and final `full_test_cmd` + `lint_cmd` pass | Unlock `tests/`, mark `state.json` as `completed`, print summary of commits and logs. | `0` |

### Resume Behavior (`--resume`)
- Reads `.workflow/state.json`, verifies `last_commit_sha` matches or is an ancestor of `HEAD`.
- Runs `git reset --hard <last_commit_sha>` and `git clean -fd -e .workflow/` to discard any half-finished files from the crashed step.
- Re-applies `tests/` read-only lock if resuming at Stage 8 or Stage 9.
- Continues from the next incomplete stage/milestone without repeating committed steps or duplicating entries in `dev-log.md` / `tests-log.md`.

---

## 6. Acceptance Criteria

1. **Given** a project directory containing only a valid `spec.md` and a mock `agy` binary where Iteration 1 audit returns 1 blocker and Iteration 2 audit returns 0 blockers, **when** `autoflow run --level 0 <dir>` executes, **then** the spec loop exits early after Iteration 2 (skipping Iteration 3), commits `docs(spec): apply audit iteration 1`, and proceeds directly to `architecture.md`.
2. **Given** a mock `agy` binary whose spec audit returns 1 blocker on all 3 iterations and on the post-iteration-3 check, **when** `autoflow run <dir>` executes with default flags, **then** the orchestrator halts with exit code `4`, does not generate `architecture.md`, and preserves all 3 `docs(spec)` commits and reports under `.workflow/reports/`.
3. **Given** a 2-milestone plan under Option A where the test-writer generates valid failing tests for `m1` and `m2`, **when** the developer session for `m1` attempts to modify a file inside `tests/`, **then** the orchestrator detects the violation via Git diff against `tests_lock_sha`, restores `tests/`, rejects the attempt, and retries with the violation message rather than committing.
4. **Given** a developer session for `m2` that writes valid code passing `m2` tests but breaks an `m1` test, **when** the `m2` gate runs, **then** cumulative verification (`m1` and `m2`) fails the gate and triggers a retry instead of committing a regression.
5. **Given** any LLM session output that writes a U+2014 or U+2013 character into any staged code file, documentation file, or JSON summary, **when** the pre-commit gate runs, **then** the gate rejects the commit with the exact `file:line` location and zero commits contain long dashes.
6. **Given** a successful `--level 0` run across 2 milestones, **when** inspecting the repository after exit code `0`, **then** `tests/` is writable again, `dev-log.md` contains ordered entries for `m0`, `m1`, and `m2`, `tests-log.md` contains ordered entries for `m1` and `m2`, and Git history contains distinct tagged commits (`chore(init)`, `docs(spec)`, `docs(arch)`, `docs(plan)`, `docs(rules)`, `chore(m0)`, `test(m1)`, `test(m2)`, `feat(m1)`, `feat(m2)`).
7. **Given** a `--level 1` run where the post-`m1` verifier reports 1 blocker and the post-`m2` verifier reports 0 blockers, **when** execution completes, **then** a `fix(m1): resolve verification findings` commit and `dev-log.md` fix entry exist, while no fix session or fix commit is created for `m2`.
8. **Given** a run terminated by `SIGTERM` mid-way through `m2`, **when** the user runs `autoflow run --resume <dir>`, **then** `tests/` was left writable after `SIGTERM`, `--resume` cleans partial `m2` artifacts, re-locks `tests/`, completes `m2`, and neither `dev-log.md` nor `tests-log.md` has duplicate entries.
9. **Given** `--model-audit foo --model-build bar --agy-no-server=true --agy-sandbox=true`, **when** inspecting argv passed to the mock `agy` binary across stages, **then** every call includes `--disable-slash-commands`, `--no-server`, `--print-timeout`, and `--log-file`; read-only audits include `--mode plan --model foo`; write stages include `--mode auto --dangerously-skip-permissions --sandbox`; and build stages include `--model bar`.

---

## 7. What Not to Build (Explicit Out-of-Scope)

- No web UI, HTTP server, daemon, background service, or database (SQLite/Postgres).
- No direct LLM HTTP API clients or SDK integrations; all model calls go strictly through the `agy` CLI subprocess.
- No parallel milestone execution; milestones execute strictly sequentially to preserve linear Git history and cumulative test invariants.
- No comment-ratio or AST comment-counting linter inside the orchestrator (comment minimalism is guided via `RULES.md` only).
- No automatic pushing to remote Git repositories (`git push`), PR creation, or CI/CD triggers.
- No interactive TUI menus or interactive prompts during `autoflow run`; the run command is strictly non-interactive.
- No Windows-specific ACL or process-job implementation in v0.1.0 (Linux/POSIX process groups and permissions only).

