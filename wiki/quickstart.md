# Developer Quickstart

## Prerequisites & Stack

Go 1.26.11 (pinned in `go.mod`; CI resolves it with `go-version-file: "go.mod"`, so a local toolchain matching the module directive is the supported configuration). The dependency set is intentionally small: `github.com/spf13/cobra` (command tree), `github.com/mattn/go-isatty` and `golang.org/x/sys` (terminal detection), `github.com/sabhiram/go-gitignore` (`.gitignore` semantics), and `gopkg.in/yaml.v3` (the config document).

Two runtime prerequisites sit outside the Go module:

- A reachable Ollama server, addressed by `OllamaURL` / `--ollama-url`, defaulting to `http://localhost:11434`. The `generate` command verifies a git work tree via `tools.VerifyGitRepo`, which shells out to `git --no-pager rev-parse --is-inside-work-tree` and surfaces `git`'s captured `stderr` on failure — so `git` must be on `PATH` and the working directory must be inside a work tree.
- A writable `.code-reducer` state directory (`security.StateDirName`) under the repository root, holding the `lock` file (`security.LockFileName`) and the cache tree `.code-reducer/cache`.

## Build, Test & Lint

Build the binary with `go build ./...`; the release workflow links a single-file binary with `go build -ldflags="-s -w" -o "dist/code-reducer" main.go` and `CGO_ENABLED=0`, which is the shape you should reproduce if you are validating a release artifact.

Test with `go test -v -race -coverprofile=coverage.out -covermode=atomic ./...`. The `-race` and `-covermode=atomic` combination is what CI enforces, so run it locally rather than plain `go test`.

Lint gates, in the order CI runs them:

1. `gofmt -l .` — must report nothing.
2. `go vet ./...`
3. `golangci-lint` with `.golangci.yml` v2 config (`errcheck`, `errorlint`, `gocritic`, `govet`, `ineffassign`, `misspell`, `revive`, `staticcheck`, `unused`, `bodyclose`). Note that `errcheck` explicitly excludes `(*os.File).Close`, `(io.Closer).Close`, `(*security.SimpleLock).Unlock`, `os.Remove`, `os.RemoveAll`, and the `fmt.Fprint*` family — do not "fix" those call sites to satisfy a stricter local config.
4. `govulncheck ./...` (installed at `golang.org/x/vuln/cmd/govulncheck@v1.1.4`) — the dependency vulnerability gate.

Workflow YAML is linted by `zizmor` in `.github/workflows/security.yml`; edits to any workflow under `.github/workflows/` must keep that job green.

## Configuration & CLI Surface

Resolution is layered once, in `internal/config`: defaults < `.code-reducer.yaml` < environment < flags. A missing `.code-reducer.yaml` (`config.ConfigFileName`) is tolerated; a malformed one aborts with `load configuration: ...` rather than degrading to defaults. Normalization is a post-pass over the merged result, so `OllamaURL` is scheme-qualified, `NumCtx` is `"auto"`, `"max"`, or a canonicalized positive integer, and `Ignore` is trimmed and duplicate-free by the time `internal/ollama` sees it.

Defaults you inherit when nothing overrides them: `DefaultOllamaURL = "http://localhost:11434"`, `DefaultNumCtx = "auto"`, `DefaultKeepAlive = "10m"`, `DefaultReasoningEffort = "low"`, `DefaultExtractReasoningEffort = "off"`, `DefaultDocsDir = "wiki"`, `DefaultLanguage = "English"`.

Environment variables consumed by `internal/config`: `CODE_REDUCER_MODEL`, `CODE_REDUCER_OLLAMA_URL`, `OLLAMA_HOST`, `CODE_REDUCER_NUM_CTX`, `CODE_REDUCER_KEEP_ALIVE`, `CODE_REDUCER_REASONING_EFFORT`, `CODE_REDUCER_EXTRACT_REASONING_EFFORT`, `CODE_REDUCER_DOCS_DIR`, `CODE_REDUCER_LANGUAGE`. `OLLAMA_HOST` is overlaid before `CODE_REDUCER_OLLAMA_URL`, so the tool-scoped variable wins.

Two caveats that bite during setup:

- Blank means "inherit", not "unset". `overlayString` treats a whitespace-only value as absent, so an env var or flag cannot clear a file-provided string; edit the file instead.
- `Ignore`, `Sampling`, `ExtraInstructions`, and `Prompts` are replaced wholesale by whichever layer supplies them. There is no list append semantics and no env/flag path for these four fields.

Persistent flags on `RootCmd`: `--model`, `--ollama-url`, `--num-ctx`, `--effort`, `--docs-dir`, `--language`. Commands: `generate` (`--force`, `--extract-effort`), `search <query>` (`--path`/`-p`, `--limit`/`-n`), `read <doc_path>` (`--section`/`-s`), `cache stats`, `cache clean`, `setup`. `root.go` sets `SilenceUsage`/`SilenceErrors` and `CompletionOptions.DisableDefaultCmd`, so failure diagnostics come from `main.go` on `os.Stderr` as `Execution failed: %v` with exit status 1.

## Task Routing

| Task | Source Files | Module Doc |
| --- | --- | --- |
| Add or change a CLI command, flag, or the interactive wizard | `main.go`, `cmd/root.go`, `cmd/generate.go`, `cmd/search.go`, `cmd/read.go`, `cmd/cache.go`, `cmd/setup.go` | [modules/cmd.md](modules/cmd.md) |
| Change a config key, its YAML schema, precedence, or validation | `internal/config/config.go`, `internal/config/io.go`, `internal/config/resolve.go` | [modules/internal/config.md](modules/internal/config.md) |
| Tune the Ollama request, sampling params, think-effort resolution, or `num_ctx` budget | `internal/ollama/client.go`, `internal/ollama/metadata.go` | [modules/internal/ollama.md](modules/internal/ollama.md) |
| Change prompt wording, cache key composition, token budgeting, or document rendering | `internal/pipeline/runner.go`, `internal/pipeline/prompts.go`, `internal/pipeline/budget.go`, `internal/pipeline/render.go`, `internal/pipeline/finalize.go` | [modules/internal/pipeline.md](modules/internal/pipeline.md) |
| Change repository discovery, symbol extraction, or the generated repo map | `internal/analyze/discover.go`, `internal/analyze/types.go`, `internal/analyze/extract_go.go`, `internal/analyze/extract_generic.go`, `internal/analyze/graph.go` | [modules/internal/analyze.md](modules/internal/analyze.md) |
| Change cache identity or on-disk artifact layout under `.code-reducer/cache` | `internal/cache/cache.go`, `internal/cache/keys.go` | [modules/internal/cache.md](modules/internal/cache.md) |
| Change full-text search ranking, anchor addressing, or section reads | `internal/search/search.go` | [modules/internal/search.md](modules/internal/search.md) |
| Change path containment, the lock file, or state directory permissions | `internal/security/security.go` | [modules/internal/security.md](modules/internal/security.md) |
| Change filesystem helpers, atomic writes, `.gitignore` handling, or the `git` subprocess call | `internal/tools/file_tools.go`, `internal/tools/git_tools.go`, `internal/tools/markdown.go` | [modules/internal/tools.md](modules/internal/tools.md) |
| Change CI, release matrix, CodeQL, or Pages deployment | `.github/workflows/ci.yml`, `.github/workflows/release.yml`, `.github/workflows/security.yml`, `.github/workflows/codeql.yml`, `.github/workflows/deploy.yml` | [modules/root.md](modules/root.md) |
