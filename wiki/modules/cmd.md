# Module: cmd

> **Module:** `cmd` | **Source Files:** `cache.go`, `generate.go`, `read.go`, `root.go`, `search.go`, `setup.go`
> **Depends On:** [`internal/cache`](internal/cache.md), [`internal/config`](internal/config.md), [`internal/ollama`](internal/ollama.md), [`internal/pipeline`](internal/pipeline.md), [`internal/search`](internal/search.md), [`internal/security`](internal/security.md), [`internal/tools`](internal/tools.md) | **Used By:** [`.`](root.md)

## Purpose & Responsibilities

`cmd` is the process entry-point adapter: it is the only package that knows about the command-line surface of `code-reducer`, and the only package that binds human input (flags, stdin prompts) to the domain types of every other module. Everything below `main.go` receives a fully-resolved `config.Config` plus a `repoRoot`; nothing above it ever sees a prompt string or a cobra pointer.

Three distinct responsibilities live here:

- **Command wiring.** `RootCmd` and its subcommands are declared with `github.com/spf13/cobra`, registered from package-level `init` functions so that importing the package is sufficient to build the command tree consumed by `main.go`.
- **Input normalisation.** Flag values are collapsed into a single `config.CLIFlags` value and handed to `config.Resolve`, which owns the precedence order between defaults, `.code-reducer.yaml`, environment, and flags. The command layer deliberately carries no policy about what wins.
- **Presentation of results.** Every command formats a human-oriented view (`cache stats` counts, `search` ranked hits, `generate`'s cache-hit and Ollama summary lines) rather than a machine contract; the reusable artefacts remain in the library packages.

The exported surface is intentionally small: `RootCmd` (the tree) and `RunSetupFlow` (the wizard), the latter being the seam that lets `generate` bootstrap configuration without spawning a second process.

## Key Flows & Interactions

Every command except `cache` resolves its working directory with `os.Getwd()` and funnels through `resolveCurrentConfig`, so the repo root is the invocation directory — there is no repository-root flag to thread. `generate` is the only flow with multiple stages, and the only one that can mutate on-disk configuration:

```mermaid
flowchart TD
  A["root.go persistent flags"] --> B["resolveCurrentConfig"]
  B --> C["config.Resolve overlay"]
  C --> D{"cfg.Model empty?"}
  D -->|"yes, TTY stdin"| E["RunSetupFlow saves .code-reducer.yaml"]
  E --> F["config.Resolve re-read"]
  D -->|"no"| G["tools.VerifyGitRepo"]
  F --> G
  G --> H["pipeline.Run then printGenerateSummary"]
```

The `search` and `read` commands are a pair by design: `search` prints ranked `Target` values, `read` consumes exactly one of them (optionally combined with `-s`/`--section`). Because `search` is fed a query rather than a path, `read` normalises two addressing forms — a `#anchor` suffix supplied inline, and a human heading title supplied via `--section` which is converted with `tools.SlugifyHeading` before delegation to `search.ReadWikiSection`.

`setup` and the interactive branch of `generate` share `RunSetupFlow`, which takes `in io.Reader` and `out io.Writer` rather than touching `os.Stdin` directly. The wizard asks `ollama.ListModels` for local models, offers both a name and a 1-based index as the model answer, calls `ollama.Inspect` to print the resolved profile and think-block capabilities, and finally writes a deliberately sparse `.code-reducer.yaml` via `config.Save`.

## Design Decisions, Invariants & Gotchas

- **The flag layer is a transport, not a policy.** `cliFlags` merely mirrors six strings into `config.CLIFlags`; all overlay ordering, URL canonicalisation, and `num_ctx` validation stay in `internal/config`. A flag therefore overrides a config file only insofar as `config.Resolve` treats a non-empty string as an explicit intent — an empty flag is indistinguishable from an unset one.
- **`repoRoot` is `os.Getwd()` everywhere.** Commands operate on the current directory only; all path containment downstream relies on callers passing that same root to `security.SafeResolve`.
- **`SilenceUsage`/`SilenceErrors` on `RootCmd`.** Cobra is prevented from dumping usage text or a duplicate error line, leaving error reporting to the root `main.go`. `CompletionOptions.DisableDefaultCmd` suppresses the generated `completion` command, keeping the visible verb list to the intended set.
- **Setup is best-effort by construction.** `loadInitialSetupConfig` discards any resolution error and falls back to `config.Default()`, and `RunSetupFlow` prints Ollama listing/inspection failures as advisory notes instead of aborting. A user with an unreachable server or a corrupt config can still reach a valid saved file.
- **The written config is minimal on purpose.** `RunSetupFlow` omits `OllamaURL` when it equals `config.DefaultOllamaURL` and omits `KeepAlive` when empty or equal to `config.DefaultKeepAlive`, so unset keys keep falling through to defaults and environment resolution rather than being frozen at wizard time. Fields the wizard does not ask about (`Sampling`, `ExtraInstructions`, `Prompts`) are carried over from the pre-existing resolved config untouched.
- **Model selection accepts two shapes.** `resolveModelChoice` treats a pure integer in `1..len(models)` as a positional pick into the listed models, and everything else as a literal name; an empty result is a hard error.
- **Interactive bootstrap is gated three ways.** `generate` only invokes the wizard when `cfg.Model` is empty, `config.Exists(repoRoot)` is false, and `isInteractiveStdin()` reports a real terminal via `go-isatty`. Non-interactive runs therefore fail with the actionable message pointing at `code-reducer setup` or `--model` instead of blocking on stdin.
- **Cancellation is scoped to `generate` and `setup`.** Both build a `signal.NotifyContext` over `os.Interrupt` and `syscall.SIGTERM`, so a Ctrl-C propagates into `pipeline.Run` and into the Ollama streaming client rather than killing mid-write without context.
- **Prompt reads tolerate EOF.** `promptString` treats end-of-stream as "accept the default", which makes the wizard usable under piped input and lets `RunSetupFlow` be driven from a test buffer; `promptStringList` additionally treats `clear`, `none`, and empty input as an empty ignore list.
- **`formatBytes` is package-private but shared.** It backs both `cache stats` byte totals and `setup`'s model-size column, so any change to the unit thresholds affects both surfaces.
- **`cache` treats a missing directory as empty, not as an error.** Both `stats` and `clean` probe `.code-reducer/<StateDirName>/cache` first and short-circuit, so the commands are idempotent on a fresh checkout.

## Component Roles

- `root.go`: declares the exported `RootCmd` (`code-reducer`) and its persistent flags `--model`, `--ollama-url`, `--num-ctx`, `--effort`, `--docs-dir`, `--language`, plus the two cross-cutting helpers `cliFlags` and `resolveCurrentConfig` that every other command calls to obtain `repoRoot` and a resolved `config.Config`.
- `generate.go`: the `generate` command and its `--force` and `--extract-effort` flags; resolves config, verifies the repository via `tools.VerifyGitRepo`, bootstraps configuration interactively when no model is set, runs `pipeline.Run` under a signal-derived context, and renders `printGenerateSummary`.
- `search.go`: the `search <query>` command with `--path`/`-p` and `--limit`/`-n`; joins the positional arguments into a single query and prints `search.SearchWiki` results in the target ordering that `read` expects.
- `read.go`: the `read <doc_path>` command with `--section`/`-s`; composes an anchor from a heading title when the argument carries no `#`, then delegates to `search.ReadWikiSection` using `cfg.DocsDir`.
- `cache.go`: the `cache` command group with `stats` and `clean` subcommands, bridging CLI output to `cache.Store.Stats` and `cache.Store.Clean` and locating the directory through `security.StateDirName`.
- `setup.go`: the exported `RunSetupFlow` wizard and the `setup` command that drives it from stdin; combines `ollama.ListModels` and `ollama.Inspect` for model discovery, persists the result through `config.Save`, and hosts the shared `formatBytes` helper.

## Public API

| Symbol | Kind | Signature | Source |
| --- | --- | --- | --- |
| `RootCmd` | var | `var RootCmd` | `root.go:21` |
| `RunSetupFlow` | func | `func RunSetupFlow(ctx context.Context, repoRoot string, in io.Reader, out io.Writer) error` | `setup.go:42` |
