# Project LLM Rules

## Core Rules (Both LLMs)

1. Write the least amount of comments possible; every variable, function, constant, and type name must be self-explanatory.
2. Never use long dashes (em-dash U+2014 or en-dash U+2013) anywhere in code, documentation, comments, or test fixtures. Use standard ASCII hyphens (`-`) only.
3. Use Go 1.23+ and the Go standard library only; do not introduce third-party dependencies or CGO.
4. Respect all exported package paths, types, constants, and function signatures defined in `architecture.md` Section 3 without breaking compatibility.
5. Never modify governance documents (`spec.md`, `architecture.md`, `plan.md`, `tests-plan.md`, `RULES.md`).
6. Handle all errors explicitly; never swallow errors silently or use `panic` for expected runtime failures.
7. Never leave unignored build binaries, cache files, or temporary artifacts in the working tree after running build, lint, or test commands.
8. Never run `git commit`, `git checkout`, `git reset`, or `git branch`.

## Developer LLM Rules

9. Never create, modify, rename, or delete any file inside `tests/`.
10. Never use wall-clock time directly where determinism is required; honor `--now` / injected clocks so timestamps and Git commits are reproducible.
11. Run every child process (`agy`, `git`, `/bin/sh`) in its own POSIX process group (`Setpgid: true`) with explicit timeouts and `SIGTERM` -> 5s -> `SIGKILL` cleanup.
12. Bound all in-memory subprocess output capture to 16 KiB tail buffers and cap rendered `agy -p` prompts strictly at 32 KiB UTF-8.
13. Perform all Git operations using explicit `GIT_DIR` and `GIT_WORK_TREE` isolation, `-c commit.gpgsign=false --no-gpg-sign`, and explicit path staging (never `git add -A`).
14. Unlock `tests/` top-down (`u+w`, directories before files) before any `git reset --hard`, `git checkout`, or `git clean`, and guarantee unlock on exit, error, or `SIGINT`/`SIGTERM`.
15. Write state files atomically via temp file + `fsync` + `rename` after every state transition.

## Test-Writer LLM Rules

16. Create only new test files under `tests/` for the active milestone; never modify or delete previously created test files or touch any path outside `tests/`.
17. Run every test inside an isolated `t.TempDir()` with `GIT_CONFIG_GLOBAL=/dev/null` and repo-local Git identity so tests never depend on or mutate host Git config.
18. Use deterministic mock `agy` binaries via `--agy-bin` in `tests/testutil/harness.go`; never invoke a live `agy` binary or make external network calls in tests.
19. Ensure every test milestone compiles cleanly (`go test -run=^$ ./tests/...`) against `m0` stubs and fails red cleanly before its corresponding implementation milestone is built.