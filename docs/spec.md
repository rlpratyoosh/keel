# Keel (`agy` Orchestrator) Specification (v0.4.0)

This specification defines Keel's CLI contract, pipeline stages, safety invariants, data schemas, and expected behavior. It is written for human users and contributors while remaining a complete technical reference for future LLM sessions working on or with Keel.

## 1. Overview & Observable Goals

`keel` is a single-binary Go CLI orchestrator that automates an unattended, spec-driven, multi-session AI software development pipeline using the Antigravity CLI (`agy`). Starting from a project directory containing an initial `spec.md`, `keel` drives isolated, fresh-context `agy` sessions through iterative spec verification, architecture authoring, milestone planning, deterministic rules generation, upfront test generation (Option A), test directory locking, interleaved milestone implementation and optional verification (Level 1), append-only build/test logs, and granular Git checkpoints.

### Measurable Success Criteria
- Every LLM phase and milestone executes in a brand-new `agy` process with zero shared conversation history.
- Every document creation, spec iteration, test milestone, dev milestone, and Level 1 fix produces an atomic Git commit with conventional commit tags and milestone subtags (total subject line <= 72 characters).
- Deterministic post-session gates enforce `HEAD`/branch integrity, stage-scoped file boundaries, `tests/` and governance file immutability, `.workflow/` and `.keel.json` byte-level integrity, zero long dashes (U+2014, U+2013), compilation/linting, post-command worktree cleanliness, and cumulative test execution before any commit is created.
- Separate append-only logs (`dev-log.md` and `tests-log.md`) are written exclusively by `keel` after all gates pass, giving humans and downstream LLM sessions an accurate chronological map of what each milestone built.
- Any interrupted or failed run can be resumed cleanly from the last checkpoint via `--resume` without downgrading `--level`, duplicating log entries, losing `.keel.json`, wiping manual commits, or leaving `tests/` permanently read-only.

---

## 2. Configuration, Inputs & Precedence

### Precedence Order (Fresh Run)
1. CLI flags (highest priority)
2. Environment variables (prefixed with `KEEL_`)
3. Project config file (`.keel.json` in `<project-dir>`, optional)
4. Built-in defaults (lowest priority)

### Persisted Config Reconciliation on `--resume`
- `level` and `spec_iters` are persisted in `.workflow/state.json`.
- If `--level` / `KEEL_LEVEL` is not explicitly provided on `--resume`, `keel` inherits `state.level` (ignoring `.keel.json` and built-in defaults). If explicitly provided and different from `state.level`, `keel` fails fast with exit code `2`.
- If `--spec-iters` / `KEEL_SPEC_ITERS` is not explicitly provided on `--resume`, `keel` inherits `state.spec_iters`. If explicitly provided during `spec_loop` and different from `state.spec_iters`, `keel` fails fast with exit code `2`.
- All operational flags (`--max-retries`, `--step-timeout`, `--effort-*`, `--model-*`, `--agy-*`, `--prompts-dir`, `--now`, `--allow-dirty-spec`) follow normal precedence on `--resume`.

### CLI Invocation
```text
keel run [flags] <project-dir>
keel status [--json] <project-dir>
keel unlock <project-dir>
```

### Subcommand Contracts
- `keel run [flags] <project-dir>`: Runs read-only preflight checks, acquires exclusive non-blocking `flock` on `<project-dir>/.workflow/run.lock`, and executes or resumes the pipeline.
- `keel status [--json] <project-dir>`: Read-only; never acquires `run.lock` or modifies files. Reads `.workflow/state.json` and inspects `tests/` permissions on disk. Reports `status`, `exit_code`, `level`, `next_stage`, `next_spec_iter`, `next_milestone`, `next_substep`, `last_commit_sha`, `tests_locked_state`, `tests_locked_fs`, `updated_at`, and `last_error`. Prints human-readable `key: value` lines by default or a JSON object with `--json`. Exits `0` if valid, `2` if `<project-dir>` or `.workflow/state.json` does not exist, or `1` if `state.json` is malformed.
- `keel unlock <project-dir>`: Idempotently restores owner write permissions (`u+w`, top-down directories before files) on `<project-dir>/tests/` if `tests/` exists. Prints a notice and exits `0` if `tests/` does not exist. Exits `2` only if `<project-dir>` does not exist or is not a directory.

### Configuration Schema (CLI Flags, Env Vars, and `.keel.json`)

`.keel.json` uses `snake_case` keys matching the table below and rejects unknown fields (`DisallowUnknownFields`). Invalid keys or values fail fast in preflight with exit code `2`.

| CLI Flag | Env Var | `.keel.json` Key | Type | Default | Validation / Coercion Rules |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `<project-dir>` | - | - | string (path) | (required) | Must exist and be a directory; must contain readable non-empty regular file `spec.md` free of long dashes on fresh run. |
| `--level` | `KEEL_LEVEL` | `level` | int | `0` | Must be `0` or `1`. |
| `--spec-iters` | `KEEL_SPEC_ITERS` | `spec_iters` | int | `3` | Integer in range `1..5`. Max spec verify-and-fix iterations. |
| `--max-retries` | `KEEL_MAX_RETRIES` | `max_retries` | int | `2` | Integer in range `0..5`. Max retries per failed stage/milestone gate, schema error, non-auth `agy` crash, or timeout. |
| `--step-timeout` | `KEEL_STEP_TIMEOUT` | `step_timeout` | duration | `15m` | Go duration string (`> 0s`). Passed to `agy --print-timeout`; Go outer process-group kill timeout is `step_timeout + 15s`. Also caps build/lint/test commands. |
| `--resume` | `KEEL_RESUME` | - | bool | `false` | Resumes from `.workflow/state.json` (CLI/env only; rejected if present in `.keel.json`). |
| `--agy-bin` | `KEEL_AGY_BIN` | `agy_bin` | string | `agy` | Executable name on `$PATH` or absolute path (supports mock binaries in tests). |
| `--effort-audit` | `KEEL_EFFORT_AUDIT` | `effort_audit` | string | `high` | Allowed: `none`, `low`, `medium`, `high`, `xhigh`, `max`. Used for Stages 1-4 and Stage 8b audits. |
| `--effort-build` | `KEEL_EFFORT_BUILD` | `effort_build` | string | `medium` | Allowed: `none`, `low`, `medium`, `high`, `xhigh`, `max`. Used for Stages 5, 6, 8a, and 8c. |
| `--model-audit` | `KEEL_MODEL_AUDIT` | `model_audit` | string | `""` | Optional model ID passed to `agy --model` for audit/planning stages. Omitted if empty. |
| `--model-build` | `KEEL_MODEL_BUILD` | `model_build` | string | `""` | Optional model ID passed to `agy --model` for build/test/fix stages. Omitted if empty. |
| `--agy-no-server` | `KEEL_AGY_NO_SERVER` | `agy_no_server` | bool | `true` | Passes `--no-server` to `agy` for embedded process-group isolation. |
| `--agy-sandbox` | `KEEL_AGY_SANDBOX` | `agy_sandbox` | bool | `true` | Passes `--sandbox` to `agy` during write stages. |
| `--allow-dirty-spec` | `KEEL_ALLOW_DIRTY_SPEC` | `allow_dirty_spec` | bool | `false` | If `false`, pipeline halts when `spec-audit-final.json` still reports blockers. |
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

Untracked orchestrator files (idempotently added to BOTH `.gitignore` and `.git/info/exclude` in Stage 0):
- `.keel.json`: Optional user-provided project config file.
- `.workflow/run.lock`: Exclusive `flock` file preventing concurrent `keel run` invocations.
- `.workflow/state.json`: Atomic checkpoint file tracking pipeline progress.
- `.workflow/schemas/*.json`: Materialized JSON schema files read by `agy --json-schema` inside `--sandbox`.
- `.workflow/reports/spec-audit-<1..N>.json` and `spec-audit-final.json`: Saved spec audit reports.
- `.workflow/reports/diff-<tag>.patch`: Full milestone diff generated by `keel` for Stage 8b Level 1 verification.
- `.workflow/reports/verify-<tag>.json`: Saved Level 1 milestone verification reports.
- `.workflow/logs/<step>.log`: Full stdout/stderr capture per `agy` and shell command execution.
- `.workflow/logs/<step>.agy.log`: Internal CLI diagnostics written via `agy --log-file`.

---

## 3. Pipeline Stages, Contracts & Data Schemas

### 3.1 Preflight & Stage 0 (`init`) Deterministic Sequence

Preflight executes strictly in this order before any filesystem or Git mutation:
1. **Read-only validation (zero mutations):**
   - Parse CLI flags, env vars, and optional `.keel.json` (reject invalid flags/values/unknown fields -> exit `2`).
   - Verify `<project-dir>` exists and is a directory (exit `2`).
   - Verify `git` and `--agy-bin` are executable (exit `2`).
   - Verify `git config user.name` and `git config user.email` are non-empty. If `<project-dir>/.git` exists, inspect with `GIT_DIR=<project-dir>/.git`; otherwise inspect with `GIT_CEILING_DIRECTORIES=<parent-of-project-dir>` so no ancestor repository config leaks in (exit `2` if unset).
   - Validate `--prompts-dir` templates if set (exit `2`).
   - If `--resume=false`: verify `<project-dir>/spec.md` exists, is a readable non-empty regular file, and contains zero long dashes (`U+2014`, `U+2013`) (exit `2`).
2. **Lock acquisition & repo boundary validation:**
   - If `<project-dir>/.workflow` already exists, immediately acquire `flock(LOCK_EX | LOCK_NB)` on `<project-dir>/.workflow/run.lock` (exit `2` if already held).
   - If `--resume=true`: proceed directly to Section 5 Resume Behavior.
   - If `--resume=false`:
     - If `.workflow/state.json` already exists -> exit `2` (instruct user to pass `--resume` or remove `.workflow/`).
     - Check `<project-dir>/.git` directly via `os.Stat` (never traverse parent directories):
       - **If `<project-dir>/.git` does NOT exist:** inspect top-level entries of `<project-dir>` directly and fail fast with exit `2` if any entry exists outside `{spec.md, .gitignore, .keel.json, .workflow}` (preventing pre-existing user files from becoming untracked and later cleaned).
       - **If `<project-dir>/.git` DOES exist:**
         - Verify `HEAD` is not detached via `git symbolic-ref --quiet HEAD` (fail fast with exit `2` if detached; unborn branches pass this check).
         - Inspect `git status --porcelain=v1 -z --untracked-files=all`: any modified, deleted, renamed, or staged tracked file -> fail fast with exit `2`; any untracked file outside `{spec.md, .gitignore, .keel.json}` (excluding `.workflow/**`) -> fail fast with exit `2`.
   - If `<project-dir>/.workflow` does not yet exist (reached only after all read-only checks pass): create `.workflow/`, `.workflow/reports/`, `.workflow/logs/`, `.workflow/schemas/`, and acquire `flock(LOCK_EX | LOCK_NB)` on `.workflow/run.lock`.
3. **Stage 0 (`init`) execution:**
   - Materialize all 4 embedded JSON schemas under `.workflow/schemas/`.
   - If `<project-dir>/.git` does not exist, run `git init` in `<project-dir>`.
   - Idempotently append exact lines `.workflow/` and `.keel.json` (if not already present) to both `.git/info/exclude` and `.gitignore`.
   - Stage `spec.md` and `.gitignore` (`git add -- spec.md .gitignore`).
   - If `HEAD` is unborn OR `git diff --cached --quiet` exits non-zero, commit `chore(init): add initial spec`; otherwise (user already committed dash-free `spec.md` and `.gitignore` containing `.workflow/` and `.keel.json`) skip empty commit and use existing `HEAD`.
   - Record `git_head_ref`, `last_commit_sha`, `level`, `spec_iters`, `next_stage = "spec_loop"`, `next_spec_iter = 1`, `next_substep = "audit"` in `.workflow/state.json` atomically.

### 3.2 Pipeline Stage Flow

All post-session path gates evaluate full repository state using `git status --porcelain=v1 -z --untracked-files=all` after verifying `HEAD == state.last_commit_sha`, `git_head_ref` unchanged, and in-memory control-file snapshots unchanged.

| Order | Stage ID | Session Role & Mode | Allowed Mutated Paths (LLM) | Output / Action | Commit Message Format |
| :--- | :--- | :--- | :--- | :--- | :--- |
| 0 | `init` | Orchestrator (no LLM) | N/A | Section 3.1 deterministic preflight, lock, exclude/gitignore, schema materialization, initial commit (if non-empty). | `chore(init): add initial spec` |
| 1 | `spec_loop` | Alternating fresh sessions: Read-Only Verifier (`--mode plan`, `audit_report`) and Spec Fixer (`--mode auto`) | Verifier: none. Fixer: `spec.md` only. | Loop `i = next_spec_iter..spec_iters`:<br>- **`audit`:** Audit `spec.md` -> save `spec-audit-<i>.json`. If `len(blockers) == 0`, advance state to `next_stage = "architecture"` and break; else advance state to `next_substep = "fix"`.<br>- **`fix`:** Patch `spec.md` from `spec-audit-<i>.json` -> verify non-empty diff, path gate, zero long dashes -> commit `docs(spec): apply audit iteration <i>`. Advance state to `audit` for `i+1`, or `final_audit` if `i == spec_iters`.<br>- **`final_audit`:** One read-only audit saved to `spec-audit-final.json`. If `len(blockers) == 0` or `--allow-dirty-spec=true`, advance state to `architecture`; else persist `status = "failed"`, `exit_code = 4`, halt. | `docs(spec): apply audit iteration <i>` |
| 2 | `architecture` | Fresh Architect session (`--mode auto`) | `architecture.md` only. | Reads `spec.md`; writes `architecture.md` with explicit file paths, types, public signatures, test framework setup for `m0`, and `tests/` discovery conventions. Verify non-empty diff, path gate, zero long dashes -> commit -> advance state to `planning`. | `docs(arch): add system architecture` |
| 3 | `planning` | Fresh Planner session (`--mode auto`) | `plan.md`, `tests-plan.md`, `milestones.json` only. | Reads `spec.md` + `architecture.md`; writes `plan.md`, `tests-plan.md`, and `milestones.json`. Validate `milestones.json` schema, exact 1-to-1 ordered parity across all lines matching `^## m[0-9]+:` (`plan.md`: `^## m0:` then `^## m1:`..`^## mN:` with no missing/extra/duplicate milestone headings; `tests-plan.md`: `^## m1:`..`^## mN:` with no missing/extra/duplicate milestone headings; other non-milestone headings such as `## Overview` are permitted), zero long dashes -> commit -> record `milestones_sha256` and advance state to `rules`. | `docs(plan): add build and test plans` |
| 4 | `rules` | Fresh Rules session (`--mode plan`, `rules_doc`) + Orchestrator write | LLM: none. Orchestrator writes `RULES.md`. | Reads `spec.md`, `architecture.md`, `plan.md`; returns `rules_doc.schema.json`. Validate JSON + zero long dashes in memory; orchestrator deterministically writes `RULES.md` (`## Mandatory Base Rules` + `## Project-Specific Rules`) -> commit -> advance state to `milestone_0`. | `docs(rules): add project llm rules` |
| 5 | `milestone_0` | Fresh Dev session (`--mode auto`, `milestone_report`) | Any path EXCEPT governance docs (`spec.md`, `architecture.md`, `plan.md`, `tests-plan.md`, `milestones.json`, `RULES.md`, `dev-log.md`, `tests-log.md`, `.keel.json`, `.workflow/**`). | Builds Milestone 0 (project setup, `.gitignore` for build/test artifacts, all test dependencies, `tests/` directory, linter config, compilable public stubs per `architecture.md`). Gate: (1) `HEAD`/control-file integrity check; (2) pre-command path gate recording authorized dirty/untracked set + verifying `.gitignore` still contains exact lines `.workflow/` and `.keel.json`; (3) `milestone_report` dash check; (4) `build_cmd` exit `0`, `lint_cmd` exit `0` (if non-empty); (5) post-command `git status --porcelain=v1 -z --untracked-files=all` must match the pre-command verified set (zero new unignored artifacts or unexpected mutations); (6) non-empty diff, append to `dev-log.md`, stage authorized set + `dev-log.md`, staged dash check -> commit -> advance state to `test_milestones` (`next_milestone = 1`). | `chore(m0): initialize project setup and stubs` |
| 6 | `test_milestones` | Fresh Test-Writer session (`--mode auto`, `milestone_report`) per `mK` (`next_milestone..N`) | New untracked files under `tests/` only; MUST NOT modify/delete prior `tests/` files (`m1..m(K-1)`) or touch any path outside `tests/`. | Writes tests for `mK` per `tests-plan.md`, `architecture.md`, `spec.md`, `RULES.md`, and read-only `tests-log.md`. Gate: (1) `HEAD`/control-file integrity check; (2) pre-command path gate capturing exact list `new_test_files` of newly added non-empty files under `tests/` (>= 1 file, zero tracked mutations); (3) `milestone_report` dash check; (4) `test_compile_cmd` exit `0`; (5) `mK`'s `test_cmd` fails red cleanly (if `test_cmd` matches regex `(?i)\bpytest\b`, ONLY exit code `1` passes; otherwise exit codes `1..125` pass); (6) post-command check verifying `HEAD`/control files unchanged and zero tracked files mutated; (7) append to `tests-log.md`, stage ONLY `new_test_files` + `tests-log.md`, scan staged files for long dashes -> commit -> immediately run `git clean -fd -e .workflow/ -e .keel.json` to clear runner-generated untracked artifacts before advancing to `m(K+1)` or `lock_tests`. | `test(mK): add tests for <commit_summary>` |
| 7 | `lock_tests` | Orchestrator (no LLM) | N/A | Records `tests_lock_sha = HEAD`, `prev_milestone_sha = HEAD`, `tests_locked = true`, `next_stage = "implementation_loop"`, `next_milestone = 1`, `next_substep = "dev"` in `state.json`. Recursively removes write bits on `tests/` (`a-w`). | *(no commit)* |
| 8 | `implementation_loop` | Interleaved per-milestone loop for `k = next_milestone..N`: `8a` (`dev`), then if `level == 1`: `8b` (`verify`) and conditional `8c` (`fix`) | `8a` and `8c`: any path EXCEPT permanently frozen set (`tests/**`, `spec.md`, `architecture.md`, `plan.md`, `tests-plan.md`, `milestones.json`, `RULES.md`, `tests-log.md`), `dev-log.md`, `.keel.json`, `.workflow/**`. `8b`: none. | **`8a` (`dev`):** Implements `mK` -> returns `milestone_report`. Dev gate: (1) `HEAD`/control-file integrity check; (2) pre-command path gate verifying permanently frozen set untouched against BOTH `tests_lock_sha` and `HEAD` (zero untracked files under `tests/`), `dev-log.md` untouched against `HEAD`, `.gitignore` still contains exact lines `.workflow/` and `.keel.json`, recording authorized dirty/untracked set; (3) `milestone_report` dash check; (4) `build_cmd` exit `0`, `lint_cmd` exit `0` (if non-empty), cumulative `test_cmd` for `m1..mK` all exit `0`; (5) post-command `git status --porcelain=v1 -z --untracked-files=all` must match pre-command verified set (zero leftover unignored artifacts or unexpected mutations); (6) non-empty diff, append `## mK: <Title>` to `dev-log.md`, stage authorized set + `dev-log.md`, staged dash check -> commit `feat(mK): <commit_summary>`. If `level == 0`, set `prev_milestone_sha = HEAD` and advance to `m(K+1)/dev` or `finalize`; if `level == 1`, advance to `mK/verify`.<br>**`8b` (`verify`, Level 1 only):** `keel` writes `git diff <prev_milestone_sha>..HEAD` to `.workflow/reports/diff-mK.patch`, then runs strictly one fresh `--mode plan` session (`audit_report`) inspecting range + patch against `spec.md`, `architecture.md`, `RULES.md` -> saves `verify-mK.json` -> asserts clean tree + intact control-file snapshots. If `len(blockers) == 0`, set `prev_milestone_sha = HEAD` and advance to `m(K+1)/dev` or `finalize`; else advance to `mK/fix`.<br>**`8c` (`fix`, Level 1 only):** Strictly at most one fix pass (bounded by `max_retries`). Fresh `--mode auto` fixer (`milestone_report`) resolves `verify-mK.json` blockers -> full `8a` dev gate -> append `## mK (fix): <Title>` to `dev-log.md` -> commit `fix(mK): resolve verification findings` -> set `prev_milestone_sha = HEAD` and advance to `m(K+1)/dev` or `finalize`. | `feat(mK): <commit_summary>`<br><br>`fix(mK): resolve verification findings` |
| 9 | `finalize` | Orchestrator (no LLM) | N/A | Verifies `milestones_sha256`, runs `full_test_cmd` and `lint_cmd` (if non-empty). On pass: unlocks `tests/` (`u+w` top-down), marks `state.json` `status = "completed"`, `next_stage = "done"`, `exit_code = 0`, `tests_locked = false`. On failure: unlocks `tests/`, marks `status = "failed"`, `exit_code = 6`, exits `6`. | *(no commit)* |

### 3.3 Mandatory Immutable Rules in `RULES.md`

In Stage 4, `keel` deterministically writes `RULES.md` by placing this exact canonical header block first, followed by `## Project-Specific Rules` rendered from `rules_doc.schema.json`:

```markdown
# Project LLM Rules

## Mandatory Base Rules
1. The developer LLM must never create, modify, rename, or delete any file inside `tests/` or any governance document (`spec.md`, `architecture.md`, `plan.md`, `tests-plan.md`, `milestones.json`, `RULES.md`).
2. Write the least amount of comments possible; every variable, function, constant, and type name must be self-explanatory.
3. Never use long dashes (em-dash U+2014 or en-dash U+2013) anywhere in code, documentation, comments, or reports. Use standard ASCII hyphens (`-`) only.
4. Neither LLM may directly edit `dev-log.md` or `tests-log.md`; milestone explanations must be returned only via the structured JSON response so `keel` can append them safely.
5. Never run `git commit`, `git checkout`, `git reset`, `git branch`, or modify `.workflow/` or `.keel.json`.
```

### 3.4 Append-Only Explanation Logs (`dev-log.md` and `tests-log.md`)

- `dev-log.md` receives one appended section per Milestone 0, each dev Milestone `m1..mN`, and each Level 1 fix that executes.
- `tests-log.md` receives one appended section per test Milestone `m1..mN`.
- Only `keel` writes to these files, strictly *after* all gates (including in-memory long-dash validation of `milestone_report`) pass and immediately before `git commit`. Failed retries never write to either file.
- Markdown logs omit wall-clock timestamps to keep diffs deterministic.
- Heading format:
  - `m0`, `dev`, `test`: `## <Tag>: <Title>`
  - `level1-fix`: `## <Tag> (fix): <Title>`
- Section body format:
```markdown
## <Tag>[ (fix)]: <Title>

- **Role:** <dev | test | level1-fix>
- **Summary:** <concise 2-4 sentence architectural explanation of what was built>
- **Key Files:**
  - `<path>`: <responsibility>
- **Contracts & Decisions:**
  - <key invariant, edge case handled, or test coverage point>
```

### 3.5 Required JSON Schemas

All `agy` structured responses use `--output-format json --json-schema <project-dir>/.workflow/schemas/<name>.json` and are validated strictly (`additionalProperties: false`) by `keel`:

1. **`audit_report.schema.json`** (Stages 1 and 8b):
   - Required fields: `status` (`"pass" | "fail"`), `blockers` (array), `nits` (array of strings).
   - Each blocker requires: `id` (string, `minLength: 1`), `category` (`"contradiction" | "ambiguity" | "missing_failure_mode" | "non_determinism" | "scope_creep" | "spec_drift" | "security"`), `location` (string, `minLength: 1`), `issue` (string, `minLength: 1`), `required_fix` (string, `minLength: 1`).
   - Decision rule: `len(blockers) == 0` is the sole pass condition regardless of `status`.

2. **`milestones.schema.json`** (Stage 3 `milestones.json`):
   - Required fields: `build_cmd` (string, `minLength: 1`), `lint_cmd` (string; empty string `""` explicitly skips lint gate), `test_compile_cmd` (string, `minLength: 1`), `full_test_cmd` (string, `minLength: 1`), `milestones` (array, `minItems: 1`).
   - Each milestone requires: `id` (integer >= 1, strictly sequential `1..N`), `tag` (string matching `^m[0-9]+$` and equal to `m<id>`), `title` (string, `minLength: 1`, single-line: must not contain `\n` or `\r`), `test_cmd` (string, `minLength: 1`), `commit_summary` (string, `minLength: 3`, `maxLength: 45`, single-line: must not contain `\n` or `\r`, lowercase, no trailing period, no long dashes).

3. **`rules_doc.schema.json`** (Stage 4):
   - Required fields: `project_rules` (array of non-empty strings, `minItems: 1`, `maxItems: 25`).

4. **`milestone_report.schema.json`** (Stages 5, 6, 8a, 8c):
   - Required fields: `summary` (string, `minLength: 1`), `key_files` (array of `{path, responsibility}`, both `minLength: 1`), `contracts_and_decisions` (array of non-empty strings, `minItems: 1`).

5. **`.workflow/state.json` schema** (`snake_case`, `DisallowUnknownFields`, forward cursor representing the next step to execute):
   ```json
   {
     "schema_version": 1,
     "status": "running | interrupted | failed | completed",
     "exit_code": 0,
     "level": 0,
     "spec_iters": 3,
     "next_stage": "init | spec_loop | architecture | planning | rules | milestone_0 | test_milestones | lock_tests | implementation_loop | finalize | done",
     "next_spec_iter": 1,
     "next_milestone": 0,
     "next_substep": " | audit | fix | final_audit | dev | verify",
     "git_head_ref": "refs/heads/main",
     "last_commit_sha": "",
     "tests_lock_sha": "",
     "prev_milestone_sha": "",
     "milestones_sha256": "",
     "tests_locked": false,
     "updated_at": "2026-12-24T00:00:00Z",
     "last_error": ""
   }
   ```

### 3.6 `agy` & Shell Subprocess Execution Contract

- **Base `agy` flags** (`cwd = <project-dir>`):
  - `-p <prompt>` (rendered prompt MUST be <= 32,768 bytes UTF-8; inline retry diagnostics truncated to <= 16,384 bytes on a valid UTF-8 boundary, pointing to `.workflow/logs/<step>.log` for full output)
  - `--disable-slash-commands`
  - `--effort <level>` (`--effort-audit` for Stages 1-4 and 8b; `--effort-build` for Stages 5, 6, 8a, 8c)
  - `--print-timeout <step-timeout>` formatted via Go `time.Duration.String()` (Go outer process-group kill timeout = `step-timeout + 15s`)
  - `--log-file <project-dir>/.workflow/logs/<step>.agy.log`
  - `--no-server` (when `--agy-no-server=true`)
  - `--model <id>` (only when corresponding `--model-audit` or `--model-build` is non-empty)
  - Never pass `-c`, `--continue`, `-r`, `--conversation`, or `--resume`.
- **Mode flags:**
  - Read-only stages (Stage 1 `audit`/`final_audit`, Stage 4 `rules`, Stage 8b `verify`): `--mode plan`.
  - Write stages (Stage 1 `fix`, Stages 2, 3, 5, 6, 8a, 8c): `--mode auto --dangerously-skip-permissions` plus `--sandbox` when `--agy-sandbox=true`.
- **`agy` Exit Classification (Priority Order):**
  1. Context timeout -> retryable (clean reset); exit code `7` if exhausted.
  2. Non-zero exit matching case-insensitive auth/quota indicators in bounded `stdout`/`stderr`/`.agy.log` (`not logged in`, `authentication`, `unauthorized`, `http 401`, `quota`, `rate limit`, `http 429`, `usage limit`, `agy login`) -> immediate halt (zero retries), exit code `3`.
  3. Any other non-zero exit (transient HTTP 5xx, network drop, CLI crash) -> retryable up to `max_retries` (clean reset); exit code `8` if exhausted.
  4. Exit `0`, invalid JSON or schema mismatch (structured stages) -> retryable up to `max_retries` (clean reset); exit code `5` if exhausted.
- **JSON Output Extraction (`--output-format json`):**
  - Parse `stdout` as JSON. If the top-level object contains a CLI wrapper field (`structured_output` or `result`), extract that field (decoding if serialized as a JSON string) and validate against the stage schema; otherwise validate the top-level object directly.
- **Project Commands (`milestones.json`):**
  - Execute via `/bin/sh -c <cmd>` with `cwd = <project-dir>`, `Setpgid: true`, timeout = `step-timeout`.

---

## 4. Invariants & Bounded Resources

1. **Process-Group Isolation:** Every child process (`agy`, `git`, `/bin/sh`) starts in its own POSIX process group (`Setpgid: true`). On timeout or `SIGINT`/`SIGTERM`, `keel` signals `-pid` with `SIGTERM`, followed by `SIGKILL` after a 5-second grace period.
2. **POSIX Unlock-Before-Git-Mutation & Guaranteed Cleanup:**
   - Locking `tests/` strips write bits recursively (`a-w`).
   - Unlocking `tests/` restores owner write bits (`u+w`) **top-down** (directories before files) so POSIX `unlink`/`rename`/`create` inside `tests/` never fail with `EACCES`.
   - `keel` MUST unlock `tests/` before ANY `git checkout`, `git reset --hard`, or `git clean`, and re-lock `tests/` afterward when continuing Stage 8.
   - A `defer` block and `SIGINT`/`SIGTERM` handler guarantee `tests/` is unlocked on normal exit, error halt, or catchable signal (`keel unlock` covers `SIGKILL`).
3. **Git `HEAD`, Branch, Index, and Control-File Byte Restoration:**
   - Before every `agy` call, `keel` takes in-memory **byte snapshots** of `.git/info/exclude`, `.keel.json` (recording absence if not present), `.workflow/state.json`, all files in `.workflow/schemas/`, and all JSON reports in `.workflow/reports/*.json`, plus exact directory file lists for `.workflow/schemas/` and `.workflow/reports/`, and the SHA-256 hash of `.workflow/reports/diff-mK.patch` when present. `keel` never re-reads `.keel.json` or `state.json` from disk mid-run.
   - After EVERY `agy` session, assert:
     - `git rev-parse HEAD == state.last_commit_sha` and `git symbolic-ref --quiet HEAD == state.git_head_ref`.
     - Exact byte equality (and SHA-256 for `diff-mK.patch`) and exact file-list equality across all snapshotted control files (ignoring `.workflow/logs/`).
   - On any `HEAD`/branch or control-file tampering violation:
     1. Unlock `tests/` if locked.
     2. Restore modified/deleted control files from in-memory byte snapshots (delete `.keel.json` if it was absent prior to the call), delete any unauthorized files added to `.workflow/schemas/` or `.workflow/reports/`, and regenerate `.workflow/reports/diff-mK.patch` from `git diff <prev_milestone_sha>..HEAD` if in Stage 8b.
     3. Restore branch and worktree explicitly via `git symbolic-ref HEAD <state.git_head_ref>`, `git reset --hard <state.last_commit_sha>`, and `git clean -fd -e .workflow/ -e .keel.json`.
     4. Re-lock `tests/` if in Stage 8 and reject/retry.
   - Before committing any stage, run `git reset` to clear any LLM index staging and stage ONLY the gate-verified authorized file paths plus orchestrator-written logs (never blind `git add -A`).
4. **Dual-Baseline Governance & `tests/` Immutability:**
   - Because OS write bits do not block UID 0 (`root`), Git verification is always authoritative.
   - In Stages 8a and 8c:
     - Permanently frozen paths (`tests/**`, `spec.md`, `architecture.md`, `plan.md`, `tests-plan.md`, `milestones.json`, `RULES.md`, `tests-log.md`) MUST show zero diff against BOTH `tests_lock_sha` and `HEAD`, and zero untracked files under `tests/`.
     - `dev-log.md` MUST show zero diff against `HEAD` (`state.last_commit_sha`) before `keel` appends to it.
   - In Stages 5, 8a, and 8c, `.gitignore` MUST retain exact lines `.workflow/` and `.keel.json`.
   - `milestones.json` SHA-256 is verified against `state.milestones_sha256` before every command execution in Stages 5-9.
5. **Git Repo Isolation & Unattended Commits:**
   - All Git invocations use `GIT_DIR=<project-dir>/.git` and `GIT_WORK_TREE=<project-dir>`.
   - Every `git commit` passes `-c commit.gpgsign=false --no-gpg-sign`, and sets `GIT_AUTHOR_DATE`/`GIT_COMMITTER_DATE` when `--now` is set.
   - Empty diffs on write stages fail the gate rather than running an empty `git commit`.
6. **Long-Dash Scanner Invariant:**
   - Seed `spec.md` is scanned in preflight (exit `2` on match).
   - All string fields in structured JSON (`milestones.json`, `rules_doc`, `milestone_report`) are scanned in memory *before* writing `RULES.md`, `dev-log.md`, or `tests-log.md`.
   - Before every commit, all staged non-binary files (`git diff --cached --name-only --diff-filter=ACMR`, skipping files with NUL bytes in first 8 KB) and the commit message are scanned for `U+2014` and `U+2013`. Any hit rejects the commit with exact `file:line`.
7. **Bounded Memory, Prompt Budget & Logs:** Full stdout/stderr streams write directly to `.workflow/logs/<step>.log`; RAM retention is capped at 16 KiB tail per command, and total rendered `agy -p` prompt size is strictly capped at 32 KiB.
8. **Atomic State Persistence & Concurrency Lock:** `.workflow/run.lock` enforces single-writer access via `flock(LOCK_EX | LOCK_NB)`. `.workflow/state.json` is written via `.workflow/state.json.tmp` + `fsync` + atomic `rename` after EVERY stage/substep transition (both commit and non-commit transitions), halt, or interrupt.
9. **Deterministic Retry Policy:**
   - Every stage (1-6, 8a, 8b, 8c) allows at most `1 + max_retries` total `agy` attempts.
   - On authorized-file gate failures (build/lint/test failure, long dash, empty diff, post-command untracked artifacts, red-test check failure), `keel` reverts any unauthorized edits (unlocking/re-locking `tests/` if needed), removes Stage 6 runner artifacts outside `new_test_files`, and **preserves** authorized dirty files so the fresh retry session fixes them incrementally.
   - On timeout, non-auth `agy` crash, schema validation failure, `HEAD`/branch/control-file tampering, or read-only stage mutation, `keel` executes full Section 4.3 control-file restoration + clean Git reset (`git symbolic-ref HEAD <git_head_ref>`, `git reset --hard <last_commit_sha>`, `git clean -fd -e .workflow/ -e .keel.json`) before retrying.

---

## 5. Failure Modes & Exit/Error Contracts

| Failure Scenario | Required Behavior | Exit Code |
| :--- | :--- | :--- |
| Unexpected internal, OS, I/O, prompt-budget (> 32 KiB), or unrecoverable Git error | Unlock `tests/` if locked, persist `status = "failed"`, `exit_code = 1`, and `last_error` in `state.json` if initialized. | `1` |
| Invalid CLI flags/config/`.keel.json`, missing `<project-dir>`, missing/empty/dash-containing `spec.md`, missing `agy`/`git`/Git identity, active `run.lock`, existing `state.json` on fresh run, detached `HEAD`, disallowed pre-existing files (Git or non-Git) on fresh run, `HEAD != last_commit_sha` or persisted `--level`/`--spec-iters` mismatch on `--resume`, or missing/corrupt required saved report on `--resume` | Fail fast during preflight without modifying Git history or working files. | `2` |
| `agy` authentication failure or quota exhaustion | Unlock `tests/` if locked, persist `status = "interrupted"`, `exit_code = 3` in `state.json`, halt cleanly for later `--resume`. | `3` |
| `spec-audit-final.json` has `len(blockers) > 0` with `--allow-dirty-spec=false` (or `--resume` on exit-4 state with valid report and `--allow-dirty-spec=false`) | Keep committed `docs(spec)` iterations and reports, persist `status = "failed"`, `exit_code = 4`, print blocker summary, halt before Stage 2. | `4` |
| Schema validation failure or invalid JSON from `agy` after exhausting `max_retries` | Reset dirty files, unlock `tests/` if locked, persist `status = "failed"`, `exit_code = 5`, halt. | `5` |
| Post-session gate failure (path violation, `HEAD`/governance/`tests/`/control-file tampering, `.gitignore` entry removal, long dash, build/lint/test failure, leftover post-command untracked artifacts, test milestone not red, empty diff) after exhausting `max_retries`, OR Stage 9 `finalize` failure | Unlock `tests/` if locked, persist `status = "failed"`, `exit_code = 6`, halt. | `6` |
| Subprocess timeout (`--step-timeout`) after exhausting `max_retries` | Kill child process group, restore control files + reset dirty state, unlock `tests/` if locked, persist `status = "failed"`, `exit_code = 7`, halt. | `7` |
| Generic non-zero `agy` exit (non-auth, non-timeout) after exhausting `max_retries` | Restore control files + reset dirty state, unlock `tests/` if locked, persist `status = "failed"`, `exit_code = 8`, halt. | `8` |
| `SIGINT` / `SIGTERM` received during execution | Kill active child process group, unlock `tests/`, persist `status = "interrupted"`, `exit_code = 130` / `143`, release `run.lock`. | `130` / `143` |
| Stage 9 `finalize` passes `full_test_cmd` and `lint_cmd` (or `--resume` on already `completed` run) | Unlock `tests/`, persist `status = "completed"`, `next_stage = "done"`, `exit_code = 0`, print summary. | `0` |

### Resume Behavior (`--resume`)
1. Acquire `.workflow/run.lock` and parse `.workflow/state.json` (exit `2` if missing; exit `1` if malformed).
2. If `state.status == "completed"` (`next_stage == "done"`): print completion notice and exit `0` without modifying files.
3. Reconcile `level` and `spec_iters` per Section 2 (exit `2` on explicit mismatch).
4. If `state.exit_code == 4` and `next_stage == "spec_loop"` and `next_substep == "final_audit"`:
   - Verify `spec-audit-final.json` exists and parses cleanly against `audit_report.schema.json` (exit `2` if missing or corrupt).
   - If `--allow-dirty-spec=false`: print blocker summary from `spec-audit-final.json` and exit `4`.
   - If `--allow-dirty-spec=true`: advance `next_stage = "architecture"`, `next_substep = ""`, `next_spec_iter = 0`, persist `state.json`.
5. Verify `git rev-parse HEAD == state.last_commit_sha` and `git symbolic-ref --quiet HEAD == state.git_head_ref` (exit `2` on mismatch so manual commits/branch switches/detached `HEAD` are never overwritten).
6. Materialize embedded schemas into `.workflow/schemas/` and ensure `.workflow/` and `.keel.json` exist in `.git/info/exclude`.
7. If `tests/` exists, restore `u+w` top-down before running `git reset --hard <last_commit_sha>` and `git clean -fd -e .workflow/ -e .keel.json`.
8. If `state.milestones_sha256 != ""`, verify `milestones.json` matches it (exit `2` on mismatch) and load into memory.
9. If resuming at a `fix` substep (`spec_loop/fix` or `implementation_loop/fix`), verify the required saved report (`spec-audit-<i>.json` or `verify-mK.json`) exists and parses cleanly (exit `2` if missing/corrupt).
10. If resuming inside Stage 8 (`implementation_loop`), re-apply `a-w` to `tests/`.
11. Continue execution from `(next_stage, next_spec_iter / next_milestone, next_substep)`.

---

## 6. Acceptance Criteria

The scenarios below describe the end-to-end behaviors covered by Keel's automated test suite under `tests/` and verified for every release.

1. **Given** a valid dash-free `spec.md` and a mock `agy` binary where Iteration 1 audit returns 1 blocker and Iteration 2 audit returns 0 blockers, **when** `keel run --level 0 <dir>` runs, **then** Stage 1 exits early after Iteration 2, commits `docs(spec): apply audit iteration 1`, and proceeds to Stage 2.
2. **Given** a mock `agy` binary whose spec audit returns 1 blocker on all 3 iterations and `spec-audit-final.json`, **when** `keel run <dir>` runs with defaults, **then** `keel` exits `4` with no `architecture.md`; and **when** re-run with `keel run --resume --allow-dirty-spec <dir>`, **then** it advances directly to Stage 2 without re-running Stage 1.
3. **Given** a non-Git `<project-dir>` containing `spec.md` plus an unrelated `notes.txt`, **when** `keel run <dir>` runs, **then** preflight fails fast with exit `2` without creating `.git` or deleting `notes.txt`; and **given** an existing `.git` repo with detached `HEAD`, **then** preflight fails fast with exit `2`.
4. **Given** a 2-milestone Option A run where `tests/` is locked at Stage 7, **when** `m1` succeeds (modifying `dev-log.md`) and `m2` runs cleanly, **then** `m2` passes the dual-baseline immutability gate without deadlocking on `dev-log.md`; and **when** `m2` attempts to edit `tests/`, `milestones.json`, `dev-log.md`, tamper with `.workflow/reports/spec-audit-1.json`, or run `git checkout -b evil && git commit`, **then** `keel` detects the violation, restores control files from byte snapshots, unlocks `tests/`, restores `git_head_ref` and `last_commit_sha` cleanly (no `EACCES`), re-locks `tests/`, and retries rather than committing.
5. **Given** an `m2` dev session that passes `m2` tests but breaks an `m1` test (or leaves unignored build artifacts after `build_cmd`), **when** the `m2` gate runs, **then** the gate fails, preserves authorized dirty files, and triggers a fresh retry session.
6. **Given** a seed `spec.md` containing U+2014, **when** `keel run <dir>` runs, **then** preflight exits `2` without creating `.git` or `.workflow/`; and **given** a `milestone_report` JSON containing U+2013 during `m1`, **then** the in-memory gate rejects the attempt before writing `dev-log.md`.
7. **Given** a successful `--level 0` run across 2 milestones where Iteration 1 spec audit returns 1 blocker, Iteration 2 returns 0 blockers, and Stage 6 `test_cmd` drops an untracked runner cache file under `tests/`, **when** `keel` exits `0`, **then** Stage 6 cleaned the runner cache before Stage 7 lock, `tests/` is writable at exit, `dev-log.md` contains `## m0:`, `## m1:`, `## m2:`, `tests-log.md` contains `## m1:`, `## m2:`, `RULES.md` starts with the exact canonical `## Mandatory Base Rules` block, and Git history contains all tagged commits (`chore(init)`, `docs(spec)`, `docs(arch)`, `docs(plan)`, `docs(rules)`, `chore(m0)`, `test(m1)`, `test(m2)`, `feat(m1)`, `feat(m2)`).
8. **Given** a `--level 1` run across 2 milestones where `verify_m1` returns 1 blocker and `verify_m2` returns 0 blockers, **when** execution completes, **then** `verify_m1` ran immediately after `feat(m1)` using `.workflow/reports/diff-m1.patch` (never inlined in argv), `fix(m1): resolve verification findings` was committed with `## m1 (fix):` in `dev-log.md` before `dev_m2` started, `verify_m2` diffed `fix(m1)..HEAD`, and no `fix(m2)` commit was created.
9. **Given** a `--level 1` run terminated by `SIGTERM` mid-way through `m2` in a directory containing `.keel.json`, **when** the user runs `keel run --resume <dir>` (without repeating `--level 1`), **then** `tests/` was left writable after `SIGTERM`, `.keel.json` survives cleanup, `level = 1` is inherited from `state.json`, `m2` completes with Level 1 verification and zero duplicate log entries; and running `keel run --resume <dir>` again afterward exits `0` as a no-op.
10. **Given** a dev milestone emitting 512 KB of stderr on failure, **when** `keel` builds the retry prompt, **then** `-p` argv stays <= 32 KiB (no `E2BIG`), references `.workflow/logs/<step>.log`, and every `agy` call includes `--disable-slash-commands`, `--no-server`, `--print-timeout`, `--log-file`, and schema paths under `.workflow/schemas/`.
11. **Given** an active `keel run <dir>` holding `.workflow/run.lock`, **when** a second `keel run <dir>` starts concurrently, **then** the second exits `2` while `keel status --json <dir>` exits `0`; and **given** a mock `agy` exiting `1` (non-auth crash) on every attempt, **then** `keel` retries `max_retries` times with clean resets and exits `8`.

---

## 7. What Not to Build (Explicit Out-of-Scope)

- No web UI, HTTP server, daemon, background service, or database (SQLite/Postgres).
- No direct LLM HTTP API clients or SDK integrations; all model calls go strictly through the `agy` CLI subprocess.
- No parallel milestone execution; milestones execute strictly sequentially to preserve linear Git history and cumulative test invariants.
- No comment-ratio or AST comment-counting linter inside `keel` (comment minimalism is guided via `RULES.md` only).
- No automatic pushing to remote Git repositories (`git push`), PR creation, or CI/CD triggers.
- No interactive TUI menus or interactive prompts during `keel run`; all commands are strictly non-interactive.
- No Windows-specific ACL or process-job implementation in v0.4.0 (Linux/POSIX process groups, `flock`, and permissions only).
