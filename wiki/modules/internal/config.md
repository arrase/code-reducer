# Module: internal/config

> **Module:** `internal/config` | **Source Files:** `config.go`, `io.go`, `resolve.go`
> **Depends On:** [`internal/ollama`](ollama.md) | **Used By:** [`cmd`](../cmd.md), [`internal/pipeline`](pipeline.md)

## Purpose & Responsibilities
`internal/config` is the single authority for *which* run parameters the rest of `code-reducer` uses. It owns the on-disk configuration document (`.code-reducer.yaml`, named by `ConfigFileName`), the schema of `Config`, the built-in defaults (`DefaultOllamaURL`, `DefaultNumCtx`, `DefaultKeepAlive`, `DefaultReasoningEffort`, `DefaultExtractReasoningEffort`, `DefaultDocsDir`, `DefaultLanguage`), and the precedence rules that combine defaults, file, environment, and caller-supplied `CLIFlags` into one immutable-per-invocation value.

Architecturally this module is a *policy* layer, not a transport layer: it decides values but never performs inference. `internal/pipeline` and `cmd` are pure consumers, so behaviour that would otherwise be scattered across command wiring and pipeline plumbing (URL shapes, `num_ctx` sentinels, keep-alive duration, docs output directory, prompt template overrides) is validated once, at one boundary, with one error vocabulary.

## Key Flows & Interactions
Resolution is a strictly ordered overlay pipeline. Each layer can only raise specificity; it can never blank a value inherited from a lower layer.

```mermaid
flowchart TD
  D["Default()"] --> L["Load(repoRoot) reads .code-reducer.yaml"]
  L --> M["mergeFileConfig"]
  M --> E["applyEnv over CODE_REDUCER_* and OLLAMA_HOST"]
  E --> F["applyFlags with CLIFlags"]
  F --> N["trim, normalizeOllamaURL, normalizeNumCtx, deduplicate"]
  N --> R["resolved Config"]
```

Two interaction properties matter to callers:

- **Missing-file tolerance is scoped.** `Resolve` swallows `os.ErrNotExist` from `Load` and proceeds with `Default()`, but any other error (malformed YAML, unreadable file) aborts with `load configuration: ...`. A broken config file fails fast instead of silently degrading to defaults.
- **The normalized `Config` is the contract.** Downstream code never re-derives precedence; `OllamaURL` is guaranteed scheme-qualified, `NumCtx` is guaranteed to be `"auto"`, `"max"`, or a canonicalized positive integer, and `Ignore` is guaranteed trimmed and duplicate-free. `internal/ollama` therefore receives already-coherent sampling and context-budget inputs rather than raw user text.

`Save` runs the inverse path: it encodes the *entire* `Config` (2-space YAML indent, `omitempty` per field) into an in-memory buffer and commits it through a temp file in the target directory, chmod `0600`, then `os.Rename`. Persistence is crash- and concurrency-tolerant at the filesystem level; it is not a merge operation.

## Design Decisions, Invariants & Gotchas
- **Precedence is defaults < file < env < flags.** Within `applyEnv`, `OLLAMA_HOST` is overlaid *before* `CODE_REDUCER_OLLAMA_URL`, so the tool-scoped variable wins over the generic Ollama variable — the same precedence users expect from Ollama's own tooling, encoded here rather than at the call site.
- **"Empty" is overloaded to mean "inherit".** `overlayString` treats a whitespace-only string as absent. Consequently there is no way to *unset* a file-provided value via env or flag; you must edit the file or pass a non-blank override. This is a deliberate trade: it makes layering idempotent at the cost of not supporting explicit negation.
- **Scalar vs. aggregate fields behave differently.** The eight string fields merge field-by-field, but `Ignore`, `Sampling`, `ExtraInstructions`, and `Prompts` are replaced wholesale (`dst.Ignore = src.Ignore`, `dst.Sampling = src.Sampling`, `dst.Prompts = src.Prompts`). A file-level `ignore` list is authoritative in its entirety — there is no list-merging or append semantics, and no env/flag override path for those four fields.
- **Normalization is a post-pass, not a per-layer filter.** Trimming, `normalizeOllamaURL`, `filepath.ToSlash(filepath.Clean(...))` on `DocsDir`, `deduplicate` on `Ignore`, and `normalizeNumCtx` run once after all layers, so they canonicalize whichever value won. This keeps each overlay layer trivial and pushes all validation into one place; `Resolve` is the only function in the module that can return a validation error, and it does so as `invalid num_ctx ...`.
- **`NumCtx` is a string on purpose.** `DefaultNumCtx = "auto"` and the accepted `"max"` sentinel must survive transport to the Ollama layer; typing it as an integer would force a decision the model's own context limit must make later. `normalizeNumCtx` lowercases and re-prints integers so `NumCtx` values compare canonically.
- **`normalizeOllamaURL` repairs shorthand.** A bare `:11434` becomes `http://localhost:11434`, a bare `host:port` becomes `http://host:port`, trailing slashes are stripped, and an empty result falls back to `DefaultOllamaURL`. Empty is therefore not a representable endpoint value after resolution.
- **`Default()` intentionally leaves `Model` empty.** Model selection stays unresolved so that env, flag, or model discovery can supply it; there is no silent guess at a default model.
- **`Save` writes verbatim, `Load` reads partially.** `Save` does not resolve or fill defaults, so persisting a partially populated `Config` produces a sparse file that will re-expand through `Default()` on the next `Resolve`. Conversely `Load` returns a zero `Config` with the parse error — never a best-effort merge — so callers that only need existence should prefer `Exists`.
- **`Exists` is a `Stat` probe.** It reports `true` whenever `Stat` succeeds, which includes a directory or an unreadable entry whose subsequent `Load` would fail. Treat `Exists` as advisory and `Load` as authoritative.
- **The `internal/ollama` dependency is type-only and one-directional.** `Config.Sampling` embeds `ollama.SamplingParams` directly instead of declaring a parallel struct, so YAML decoding and HTTP payload marshalling share one representation (including its provenance tracking) and `internal/ollama` remains free of any knowledge of configuration precedence.

## Component Roles
- `config.go`: schema and vocabulary — the `Config` and `PromptOverrides` structs with their `yaml` tags, the `ConfigFileName` constant, all `Default*` value defaults, and the environment variable names consumed by the module (`CODE_REDUCER_MODEL`, `CODE_REDUCER_OLLAMA_URL`, `OLLAMA_HOST`, `CODE_REDUCER_NUM_CTX`, `CODE_REDUCER_KEEP_ALIVE`, `CODE_REDUCER_REASONING_EFFORT`, `CODE_REDUCER_EXTRACT_REASONING_EFFORT`, `CODE_REDUCER_DOCS_DIR`, `CODE_REDUCER_LANGUAGE`).
- `io.go`: durable persistence — path derivation via `Path`, advisory presence check via `Exists`, YAML decode in `Load`, and `Save`'s encode-to-buffer plus atomic temp-file/`0600`/rename commit.
- `resolve.go`: precedence and validation — the `CLIFlags` input shape, `Resolve`'s ordered overlay of defaults, file, environment, and flags, plus `normalizeOllamaURL`, `normalizeNumCtx`, and `deduplicate` canonicalization.

## Public API

| Symbol | Kind | Signature | Source |
| --- | --- | --- | --- |
| `ConfigFileName` | const | `const ConfigFileName = ".code-reducer.yaml"` | `config.go:6` |
| `DefaultOllamaURL` | const | `const DefaultOllamaURL = "http://localhost:11434"` | `config.go:8` |
| `DefaultNumCtx` | const | `const DefaultNumCtx = "auto"` | `config.go:9` |
| `DefaultKeepAlive` | const | `const DefaultKeepAlive = "10m"` | `config.go:10` |
| `DefaultReasoningEffort` | const | `const DefaultReasoningEffort = "low"` | `config.go:11` |
| `DefaultExtractReasoningEffort` | const | `const DefaultExtractReasoningEffort = "off"` | `config.go:12` |
| `DefaultDocsDir` | const | `const DefaultDocsDir = "wiki"` | `config.go:13` |
| `DefaultLanguage` | const | `const DefaultLanguage = "English"` | `config.go:14` |
| `EnvModel` | const | `const EnvModel = "CODE_REDUCER_MODEL"` | `config.go:16` |
| `EnvOllamaURL` | const | `const EnvOllamaURL = "CODE_REDUCER_OLLAMA_URL"` | `config.go:17` |
| `EnvOllamaHost` | const | `const EnvOllamaHost = "OLLAMA_HOST"` | `config.go:18` |
| `EnvNumCtx` | const | `const EnvNumCtx = "CODE_REDUCER_NUM_CTX"` | `config.go:19` |
| `EnvKeepAlive` | const | `const EnvKeepAlive = "CODE_REDUCER_KEEP_ALIVE"` | `config.go:20` |
| `EnvReasoningEffort` | const | `const EnvReasoningEffort = "CODE_REDUCER_REASONING_EFFORT"` | `config.go:21` |
| `EnvExtractReasoningEffort` | const | `const EnvExtractReasoningEffort = "CODE_REDUCER_EXTRACT_REASONING_EFFORT"` | `config.go:22` |
| `EnvDocsDir` | const | `const EnvDocsDir = "CODE_REDUCER_DOCS_DIR"` | `config.go:23` |
| `EnvLanguage` | const | `const EnvLanguage = "CODE_REDUCER_LANGUAGE"` | `config.go:24` |
| `PromptOverrides` | struct | ``type PromptOverrides struct { FileBrief string `yaml:"file_brief,omitempty"`; Module string `yaml:"module,omitempty"`; Architecture string `yaml:"architecture,omitempty"`; Quickstart string `yaml:"quickstart,omitempty"` }`` | `config.go:27` |
| `Config` | struct | ``type Config struct { Model string `yaml:"model,omitempty"`; OllamaURL string `yaml:"ollama_url,omitempty"`; NumCtx string `yaml:"num_ctx,omitempty"`; KeepAlive string `yaml:"keep_alive,omitempty"`; ReasoningEffort string `yaml:"reasoning_effort,omitempty"`; ExtractReasoningEffort string `yaml:"extract_reasoning_effort,omitempty"`; ... (+6 more) }`` | `config.go:34` |
| `Default` | func | `func Default() Config` | `config.go:49` |
| `Path` | func | `func Path(repoRoot string) string` | `io.go:14` |
| `Exists` | func | `func Exists(repoRoot string) bool` | `io.go:18` |
| `Load` | func | `func Load(repoRoot string) (Config, error)` | `io.go:23` |
| `Save` | func | `func Save(repoRoot string, cfg Config) error` | `io.go:36` |
| `CLIFlags` | struct | `type CLIFlags struct { Model string; OllamaURL string; NumCtx string; KeepAlive string; ReasoningEffort string; ExtractReasoningEffort string; ... (+2 more) }` | `resolve.go:12` |
| `Resolve` | func | `func Resolve(repoRoot string, flags CLIFlags) (Config, error)` | `resolve.go:23` |
