# Keel Repository Rules & Engineering Guidelines

This document defines the shared conventions and safety invariants for everyone working on Keel, whether you are a human contributor or an LLM agent operating in this repository.

## Core Conventions

1. **Minimal comments, clear names:** Keep comments sparse and intentional. Prefer self-explanatory variable, function, constant, and type names.
2. **ASCII hyphens only:** Do not use long dashes (em-dash `U+2014` or en-dash `U+2013`) anywhere in code, documentation, comments, or test fixtures. Use standard ASCII hyphens (`-`).
3. **Standard library only:** Target Go 1.23+ using the Go standard library only. Do not add third-party dependencies or require CGO.
4. **Preserve public contracts:** Keep exported package paths, types, constants, and function signatures documented in `docs/architecture.md` Section 3 backward-compatible unless an intentional contract change is approved and updated across code, tests, and docs.
5. **Respect governance docs:** Do not silently alter `docs/spec.md`, `docs/architecture.md`, `docs/plan.md`, `docs/tests-plan.md`, or `RULES.md` as a side effect of unrelated code changes. Update them intentionally when requirements or contracts change.
6. **Explicit error handling:** Handle all errors explicitly. Never swallow unexpected errors silently or use `panic` for expected runtime failures.
7. **Clean working trees:** Do not leave unignored build binaries, cache files, or temporary artifacts behind after running builds, linters, or tests.
8. **Safe Git usage (automated sessions):** Automated LLM sessions working on milestones must not run `git commit`, `git checkout`, `git reset`, or `git branch`. Human contributors manage commits and branches normally.

## Implementation Invariants

These invariants apply to all production code under `cmd/` and `internal/`:

9. **Keep `tests/` immutable during implementation milestones:** When implementing a feature against an existing upfront test milestone, do not create, modify, rename, or delete files inside `tests/`. If a test itself has a bug, report it explicitly rather than silently weakening it.
10. **Deterministic time:** Avoid reading wall-clock time directly where reproducible output is required. Honor `--now` / injected timestamps so state updates and Git commits remain deterministic.
11. **Process-group isolation:** Run every child process (`agy`, `git`, `/bin/sh`) in its own POSIX process group (`Setpgid: true`) with explicit timeouts and `SIGTERM` -> 5s grace -> `SIGKILL` cleanup.
12. **Bounded memory and prompts:** Cap in-memory subprocess output capture at 16 KiB tail buffers (streaming full logs to disk) and cap rendered `agy -p` prompts strictly at 32 KiB UTF-8.
13. **Isolated, explicit Git operations:** Pass explicit `GIT_DIR` and `GIT_WORK_TREE` on Git calls, disable commit signing (`-c commit.gpgsign=false --no-gpg-sign`), and stage explicit verified paths only (never `git add -A`).
14. **Unlock before reset and on exit:** Unlock `tests/` top-down (`u+w`, directories before files) before any `git reset --hard`, `git checkout`, or `git clean`, and guarantee unlocking on normal exit, errors, and `SIGINT`/`SIGTERM`.
15. **Atomic state persistence:** Persist `.workflow/state.json` via temp file + `fsync` + atomic `rename` after every state transition.

## Testing Guidelines

These guidelines apply to all tests under `tests/`:

16. **Scoped test additions:** When authoring tests for a new milestone, add new test files under `tests/` without modifying or deleting previously accepted test files or touching paths outside `tests/`.
17. **Isolated workspaces:** Run every test inside `t.TempDir()` with `GIT_CONFIG_GLOBAL=/dev/null` and explicit repo-local Git identity so tests never depend on or mutate host Git configuration.
18. **Deterministic mocks only:** Use mock `agy` binaries via `--agy-bin` (see `tests/testutil/harness.go`). Never invoke a live `agy` binary or make external network calls in tests.
19. **Upfront red-test discipline:** For spec-driven milestones, verify that new tests compile cleanly against stubs (`go test -run=^$ ./tests/...`) and fail red for the right reason before implementation is complete.
