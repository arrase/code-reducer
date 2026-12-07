# CLI Commands & Setup Wizard

Code-Reducer exposes five top-level subcommands (`setup`, `generate`, `search`, `read`, `cache`) plus six global persistent flags.

---

## Global Persistent Flags

```text
code-reducer [subcommand] [flags]
```

| Flag | Type | Description | Example |
| :--- | :--- | :--- | :--- |
| `--model` | `string` | Ollama model name | `--model qwen4:35b-a3b` |
| `--ollama-url` | `string` | Ollama server URL (default `http://localhost:11434`) | `--ollama-url http://127.0.0.1:11434` |
| `--num-ctx` | `string` | Context window size (`auto`, `max`, or positive integer) | `--num-ctx 32768` |
| `--effort` | `string` | Synthesis reasoning effort (`off`, `low`, `medium`, `high`, `default`) | `--effort low` |
| `--docs-dir` | `string` | Output directory for generated docs (default `wiki`) | `--docs-dir docs` |
| `--language` | `string` | Target prose language (default `English`) | `--language Spanish` |

---

## Subcommands Reference

### 1. `code-reducer setup`

Runs the interactive configuration wizard to create or update `.code-reducer.yaml` (`0600`).

```bash
code-reducer setup
```

- Prompts for `ollama_url`, then queries `GET /api/tags` to display a numbered list of installed Ollama models (users can enter a number or type a model name; if Ollama is unreachable, setup prints a note and still allows manual entry).
- Queries `POST /api/show` on the selected model to print its resolved profile (context window, capabilities, thinking values/default, and declared sampling parameters).
- Prompts for `num_ctx`, `reasoning_effort`, `extract_reasoning_effort`, `docs_dir`, `language`, and comma-separated `ignore` patterns (`clear` or `none` empties the list).
- Saves a minimal `.code-reducer.yaml`, preserving any existing `sampling`, `extra_instructions`, or `prompts` overrides.

---

### 2. `code-reducer generate`

Runs the unified, idempotent 5-stage documentation pipeline (initial generation and incremental updates use the same command).

```bash
code-reducer generate [--force] [--extract-effort <level>]
```

- **Local Flags**:
  - `--force`: Bypass disk cache reads and regenerate all LLM artifacts (still persists new cache entries).
  - `--extract-effort <string>`: Override reasoning effort for Stage 1 file extraction (`off`, `low`, `default`, etc.).
- **Preconditions**: Requires a Git work tree (`tools.VerifyGitRepo`) and a configured model.
- **TTY Auto-Setup**: If `model` is empty, `.code-reducer.yaml` does not exist, and `stdin` is an interactive terminal (TTY), `generate` launches `RunSetupFlow` automatically and then re-resolves config. In non-TTY/CI environments it fails fast with an error naming `code-reducer setup` and `--model`.
- **Outputs**:
  - `<docs_dir>/index.md`, `<docs_dir>/architecture.md`, `<docs_dir>/quickstart.md`
  - Flat module pages `<docs_dir>/modules/<path>.md` (`modules/root.md` for repository root `.`)
  - Atomic cache blobs under `<repoRoot>/.code-reducer/cache/`
  - Idempotent `<!-- code-reducer:start --> ... <!-- code-reducer:end -->` block in `AGENTS.md`
  - End-of-run summary reporting written/pruned docs, per-stage disk cache hit ratios, and Ollama token/throughput telemetry.

---

### 3. `code-reducer search`

Searches generated documentation sections using pure-Go Okapi BM25 ranking and prints targets ready for `code-reducer read`.

```bash
code-reducer search <query> [--path|-p <path>] [--limit|-n <limit>]
```

- `--path`, `-p` (`[]string`): Boost sections matching the given source path, module path, or page path (`2.0x` multiplier).
- `--limit`, `-n` (`int`, default `5`): Maximum number of ranked sections to return.

```text
$ code-reducer search "ollama parameter discovery" -p internal/ollama -n 3
[1] modules/internal/ollama.md#design-decisions-invariants--gotchas (score: 6.49)
    Heading: Design Decisions, Invariants & Gotchas
    Sources: client.go, metadata.go
    Snippet: ...
```

---

### 4. `code-reducer read`

Reads a full documentation page or extracts a specific ATX heading section from `<docs_dir>`.

```bash
code-reducer read <doc_path> [--section|-s <heading-or-slug>]
```

- Accepts either `#anchor` suffix (`modules/internal/ollama.md#public-api`) or `-s`/`--section` (`modules/internal/ollama.md -s "Public API"` — automatically slugified via `tools.SlugifyHeading`).
- Automatically strips a leading `<docs_dir>/` prefix when supplied.
- Enforces `security.SafeResolve` containment inside `<docs_dir>`, rejecting path traversal, hidden files/directories, and non-`.md` files. Missing anchors return an error listing all available anchors in the page.

---

### 5. `code-reducer cache`

Inspects or clears the content-addressed disk cache under `<repoRoot>/.code-reducer/cache/`.

```bash
code-reducer cache stats
code-reducer cache clean
```

- `cache stats`: Displays cache directory, entry count, total byte size, and per-kind counts (`architecture`, `file`, `module`, `quickstart`).
- `cache clean`: Removes all cached `.json` entries from `<repoRoot>/.code-reducer/cache/`.

---

## Environment Variables

Environment variables override `.code-reducer.yaml` and yield to explicit CLI flags:

| Environment Variable | Config Field |
| :--- | :--- |
| `CODE_REDUCER_MODEL` | `model` |
| `CODE_REDUCER_OLLAMA_URL` | `ollama_url` (takes precedence over `OLLAMA_HOST`) |
| `OLLAMA_HOST` | `ollama_url` |
| `CODE_REDUCER_NUM_CTX` | `num_ctx` |
| `CODE_REDUCER_KEEP_ALIVE` | `keep_alive` |
| `CODE_REDUCER_REASONING_EFFORT` | `reasoning_effort` |
| `CODE_REDUCER_EXTRACT_REASONING_EFFORT` | `extract_reasoning_effort` |
| `CODE_REDUCER_DOCS_DIR` | `docs_dir` |
| `CODE_REDUCER_LANGUAGE` | `language` |
