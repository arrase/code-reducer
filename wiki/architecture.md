# System Architecture

## Module Dependency Graph

```mermaid
flowchart LR
    m0["root (.)"]
    m1["cmd"]
    m2["internal/analyze"]
    m3["internal/cache"]
    m4["internal/config"]
    m5["internal/ollama"]
    m6["internal/pipeline"]
    m7["internal/search"]
    m8["internal/security"]
    m9["internal/tools"]
    m0 --> m1
    m1 --> m3
    m1 --> m4
    m1 --> m5
    m1 --> m6
    m1 --> m7
    m1 --> m8
    m1 --> m9
    m2 --> m8
    m2 --> m9
    m4 --> m5
    m6 --> m2
    m6 --> m3
    m6 --> m4
    m6 --> m5
    m6 --> m8
    m6 --> m9
    m7 --> m8
    m7 --> m9
    m9 --> m8
```

## System Overview

`code-reducer` is a single-process CLI, module `github.com/arrase/code-reducer`, pinned at `go 1.26.11`. `main.go` reduces the Go lifecycle to an OS lifecycle: it calls `cmd.RootCmd.Execute()`, writes `Execution failed: %v` to `os.Stderr`, and exits with status `1`. This split — stdout for command payloads that `search`/`read` users may pipe, stderr for diagnostics — is what keeps the retrieval verbs composable from shell scripts.

Functionally the binary is a compiler whose front end is static and whose back end is a local LLM served by Ollama at `DefaultOllamaURL = "http://localhost:11434"`. It reads a git working tree, derives a deterministic in-memory model of that tree (`*analyze.RepoSnapshot`), asks a model for prose through `ollama.Client.Chat`, and writes the resulting Markdown wiki plus a cache of intermediate artifacts under the state directory `security.StateDirName = ".code-reducer"`.

The package graph is a strict one-way layering: `cmd` is the sole fan-in point; `internal/pipeline` is the only package that combines analysis, configuration, transport, and persistence; `internal/security` and `internal/tools` sit at the bottom as containment and primitive layers that everything else delegates to rather than reimplementing.

## Module Boundaries & Ownership

| Boundary | Owns | Ownership consequence |
|---|---|---|
| `.` (`main.go`) | `cmd.RootCmd.Execute()`, exit status | Adding signal handling, logging setup, or environment normalisation here would duplicate `cmd`; such behaviour belongs in the command tree. |
| `cmd` | `RootCmd`, persistent flags `--model`, `--ollama-url`, `--num-ctx`, `--effort`, `--docs-dir`, `--language`; `generate --force`, `generate --extract-effort`; `search --path`/`-p`, `--limit`/`-n`; `read --section`/`-s`; `cache stats`, `cache clean`; `setup` | Flags are transport, not policy: `cliFlags` only mirrors six strings into `config.CLIFlags`, and every overlay decision stays in `config.Resolve`. |
| `internal/config` | `ConfigFileName = ".code-reducer.yaml"`, the `Default*` constants, `EnvModel`/`EnvOllamaURL` and the remaining `CODE_REDUCER_*` variables, `Resolve`, `Load`, `Save`, `Path`, `Exists` | The normalized `Config` is the contract; `internal/ollama` receives coherent sampling and context-budget inputs instead of raw user text. |
| `internal/ollama` | `ChatRequest`, `ChatResult`, `CallStats`, `RunStats`, `ModelProfile`, `SamplingParams`, `ThinkValue`, `ResolveThink`, `ListModels`, `Inspect` | The only place that knows Ollama's polymorphic `think` encoding and its sampling-precedence chain. |
| `internal/analyze` | `Analyze`, `RepoSnapshot`, `Module`, `FileInfo`, `Symbol`, `Manifest`, the lookup tables in `discover.go`, and the `sha256Hex`/`hashParts` digests in `types.go` | Sole producer of cache identity; ordering edits here are behaviour changes. |
| `internal/pipeline` | `Run`, `RunOptions`, `RunResult`, `StageCacheStats`, the `ChatClient` seam, `SchemaVersion = "v2"`, `EstimateTokens`, `InputBudget`, `ModuleFitsDirectly`, `SplitFileStructurally`, `FinalizeMarkdown`, `PruneDocs`, `SyncAgentsMD` | The only package that turns a snapshot into shipped Markdown. |
| `internal/cache` | `Store` (`Open`, `Dir`, `Get`, `Put`, `Prune`, `Clean`, `Stats`), `Entry`, and the key constructors `RuntimeKey`, `FileBriefKey`, `ModuleKey`, `ArchKey`, `QuickstartKey` | Key derivation is domain-separated; callers must not hand-build keys. |
| `internal/security` | `SafeResolve`, `ErrPathTraversal`, `ErrLockHeld`, `SimpleLock`, `AcquireLock`, `LockFileName = "lock"` | Every path entering the filesystem and every mutual-exclusion decision is delegated here. |
| `internal/tools` | `ReadFileSafely`/`WriteFileSafely`/`RemoveFileSafely`, `WriteFileAtomic`, `LoadGitignoreMatcher`, `EnsureGitignoreEntry`, `VerifyGitRepo`, the Markdown scanner in `markdown.go` | The only subprocess boundary (`git --no-pager rev-parse --is-inside-work-tree`) and the only place atomic write is implemented. |
| `internal/search` | `SearchWiki`, `ReadWikiSection`, `SearchResult`, the BM25 constants `bm25K1`/`bm25B` | Ranking and anchor addressing are encapsulated behind two entry points consumed by `cmd`. |

## End-to-End Workflows

```mermaid
sequenceDiagram
    participant U as user
    participant C as cmd.RootCmd
    participant CFG as config.Resolve
    participant AN as analyze.Analyze
    participant OLL as ollama.Client
    participant PL as pipeline.Run
    participant CH as cache.Store

    U->>C: generate --force
    C->>CFG: overlay CLIFlags onto file and env
    CFG-->>C: normalized Config
    C->>AN: Analyze repoRoot docsDir extraIgnore
    AN-->>C: analyze.RepoSnapshot
    C->>PL: Run with RunOptions
    PL->>OLL: ChatRequest to /api/chat
    PL->>CH: Get and Put keyed by keys.go
    PL-->>C: RunResult
```

`cmd/generate.go` establishes `repoRoot` from `os.Getwd()`, gates the run on `tools.VerifyGitRepo`, bootstraps configuration interactively when no model is set, and runs the pipeline under a signal-derived context — necessary because `os.Exit` in `main` bypasses deferred work.

Two retrieval paths consume the pipeline's output: `search <query>` joins positional arguments into one query and prints `search.SearchWiki` results in the ordering that `read` expects, while `read <doc_path>` composes an anchor from a heading title when the argument carries no `#` and then delegates to `search.ReadWikiSection` against `cfg.DocsDir`. `setup` is deliberately forgiving: `loadInitialSetupConfig` discards resolution errors and falls back to `config.Default()`, so a user with an unreachable server can still reach a valid saved file.

## Cross-Cutting Invariants & Mechanisms

- **Ordered overlay.** `config.Resolve` applies defaults, then file, then environment, then flags; within `applyEnv`, `OLLAMA_HOST` is overlaid before `CODE_REDUCER_OLLAMA_URL`, so the tool-scoped variable wins. Normalization is a single post-pass (`normalizeOllamaURL`, `filepath.ToSlash(filepath.Clean(...))` on `DocsDir`, `deduplicate` on `Ignore`, `normalizeNumCtx`), which keeps each layer trivial and confines validation to one function.
- **Containment by resolution order.** `SafeResolve` resolves the root first and then only the existing prefix of the target via an upward `os.Lstat` loop, so containment is evaluated after symlink resolution and not-yet-created paths remain usable. Sentinels surface through `fmt.Errorf("%w: ...")`, enabling `errors.Is` branching.
- **Determinism as cache identity.** `internal/analyze` sorts directory, file, symbol, and module ordering and hashes every derived block (`StaticFactsHash`, `RepoMapHash`, `ManifestsHash`, `FileInfo.ContentHash`, `FileInfo.OutlineHash`); `normalizeLineEndings` folds `\r\n` before hashing so digests survive checkout-platform differences. `internal/cache` composites those digests with a prompt hash, the think-mode string, and `SchemaVersion`, and `HashStrings` length-prefixes each part with 8 big-endian bytes so field boundaries cannot be shifted.
- **Atomic publish everywhere durable state lands.** `tools.WriteFileAtomic` creates its temporary in `filepath.Dir(path)` and syncs before `Close`; `cache.Store.Put` uses `.tmp-*` in the same directory; `config.Save` encodes to a buffer before a `0600` temp-file rename. Readers observe either the previous or the new document.
- **Exclusivity by exclusive-create.** `AcquireLock` relies on `O_EXCL` at creation of `.code-reducer/lock`; `SimpleLock.Unlock` is idempotent and mutex-guarded, and the error message directs the operator to remove the file after a crash.
- **Budget arithmetic is heuristic and bounded.** `EstimateTokens` assumes roughly three bytes per token, `InputBudget` absorbs the error with a safety margin, `SplitFileStructurally` clamps upward to `minChunkTokens`, and `ollama.OutputReserve` reserves `min(NumCtx/2, 8192)` when thinking is enabled. Changing a constant shifts downstream truncation.
- **Prompt and extractor coupling.** The H2 ordering implied by `DefaultFileBriefPrompt`, `DefaultModulePrompt`, `DefaultArchitecturePrompt`, and `DefaultQuickstartPrompt` is what `cleanLLMBody`, `ExtractModulePurpose`, and `ExtractModuleCapsule` key off of; prompt builders must stay byte-deterministic for prefix reuse.
- **CI as the enforcement surface.** `.github/workflows/ci.yml` gates on `gofmt -l .`, `go vet ./...`, and `.golangci.yml`'s linter set; `.github/workflows/security.yml` adds `govulncheck`, dependency review, and `zizmor`; `.github/workflows/release.yml` builds the `linux`/`windows`/`darwin` × `amd64`/`arm64`/`386` matrix with `CGO_ENABLED=0` and `-ldflags="-s -w"`.

## Tradeoffs & Limitations

- **"Empty" means "inherit".** `overlayString` treats whitespace-only values as absent, so a file-provided value cannot be unset from the environment or the command line; the remedy is editing `.code-reducer.yaml` or passing a non-blank override. Layering is thereby idempotent at the cost of explicit negation.
- **Aggregate fields replace wholesale.** `Ignore`, `Sampling`, `ExtraInstructions`, and `Prompts` are assigned by value, and there is no env/flag path for them; a file-level `ignore` list is authoritative in its entirety.
- **Cache misses are cheap, corruption is not.** `Get` maps `os.ErrNotExist` to a miss but returns a wrapped error on decode failure, and a single unreadable entry aborts `Store.Stats` in aggregate. Recovery is `cache clean`, and `Prune` requires the full active-key set precisely because the directory listing is the index.
- **Ordering edits are invalidation events.** Because cache keys cascade and `SchemaVersion = "v2"` sits inside the runtime key, changing an ordering rule or bumping the version forces full re-generation of file briefs, module bodies, architecture, and quickstart entries — intended, but expensive.
- **Graceful degradation over loud failure.** A directory whose Go files fail `go/parser` still yields a module with missing symbols, and unsupported think efforts fall back to the model default with a warning; runs succeed with reduced fidelity rather than aborting.
- **Asymmetric extraction depth.** `extract_go.go` is parser-backed and bounded by `maxStructFields`, `maxInterfaceMethods`, `maxLiteralRunes`, and `maxDocRunes`, while `extract_generic.go` fills the remaining languages line-oriented; `Module.Path` is consequently always a directory path such as `"."` rather than a Go import path.
- **Status carries no classification.** Any error collapses to exit `1`, so automation must discriminate on the diagnostics text on stderr, and all release-cleanup work must complete inside the command path because `os.Exit` skips deferred work.
- **Single-file ignore input.** `LoadGitignore` parses `<repoRoot>/.gitignore` only; broader ignore sources must be supplied as `extraPatterns` in `LoadGitignoreMatcher`, which occupies the later positions of the compiled matcher.
