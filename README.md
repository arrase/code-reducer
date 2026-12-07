# Code-Reducer

[![Quality Gate Status](https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&metric=alert_status)](https://sonarcloud.io/summary/overall?id=arrase_code-reducer)
[![Coverage](https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&metric=coverage)](https://sonarcloud.io/summary/overall?id=arrase_code-reducer)
[![Bugs](https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&metric=bugs)](https://sonarcloud.io/summary/overall?id=arrase_code-reducer)
[![Vulnerabilities](https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&metric=vulnerabilities)](https://sonarcloud.io/summary/overall?id=arrase_code-reducer)
[![Code Smells](https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&metric=code_smells)](https://sonarcloud.io/summary/overall?id=arrase_code-reducer)
[![Technical Debt](https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&metric=sqale_index)](https://sonarcloud.io/summary/overall?id=arrase_code-reducer)
[![Duplicated Lines (%)](https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&metric=duplicated_lines_density)](https://sonarcloud.io/summary/overall?id=arrase_code-reducer)
[![Security Rating](https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&metric=security_rating)](https://sonarcloud.io/summary/overall?id=arrase_code-reducer)
[![Reliability Rating](https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&metric=reliability_rating)](https://sonarcloud.io/summary/overall?id=arrase_code-reducer)
[![Maintainability Rating](https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&metric=sqale_rating)](https://sonarcloud.io/summary/overall?id=arrase_code-reducer)
[![Lines of Code](https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&metric=ncloc)](https://sonarcloud.io/summary/overall?id=arrase_code-reducer)

**Code-Reducer** is a lightweight Go CLI that generates, verifies, and queries grounded architecture and module documentation wikis for codebases using local LLMs via **Ollama**.

Built for **private, local-first workflows**, Code-Reducer pairs offline static AST/symbol/dependency analysis with a sequential, KV-cache-friendly LLM pipeline and a content-addressed Merkle disk cache. Full documentation is published at [arrase.github.io/code-reducer](https://arrase.github.io/code-reducer/).

---

## Key Capabilities

* **Offline Static Ground Truth (`internal/analyze`)**: Parses Go ASTs (`go/parser`, `go/ast`) and polyglot sources (Python, JS/TS, Rust, Terraform/HCL, etc.), reads project manifests (`go.mod`, `Makefile`, `Dockerfile`, `.golangci.yml`, `.github/workflows/*.yml`, etc.), builds the internal module dependency graph in topological order, and renders deterministic `## Public API` tables and Mermaid dependency graphs.
* **Ollama `/api/show` Auto-Discovery & KV/SSM Cache Optimization (`internal/ollama`, `internal/pipeline`)**: Introspects capabilities, max context length, thinking modes (`false`, `low`, `medium`, `high`, etc.), and declared sampling parameters automatically. Uses one byte-identical system prompt across every call, prefix-first user messages, a fixed `num_ctx`, sequential phase-batched execution (at most one thinking-level switch per run), and a shared `GlobalProjectContext` prefix between `architecture.md` and `quickstart.md`.
* **Fast-Path Staged Pipeline**: Modules that fit within the thinking-aware input budget skip file-level extraction completely and pass raw source directly to module synthesis; only oversized modules trigger Stage 1 structural file briefs.
* **Content-Addressed Merkle Disk Cache (`internal/cache`)**: Stores immutable JSON artifacts atomically under `<repoRoot>/.code-reducer/cache/` keyed by stage-scoped SHA-256 Merkle digests (`RuntimeKey`, `FileBriefKey`, `ModuleKey`, `ArchKey`, `QuickstartKey`). Unchanged modules never rebuild on unrelated edits, interrupted runs resume cleanly, and switching branches reuses cached artifacts with zero LLM calls.
* **Deterministic Finalizer & Flat Wiki Layout**: Writes clean flat module pages (`<docs_dir>/modules/<path>.md`), sanitizes/validates Mermaid blocks, verifies and normalizes internal Markdown links, generates `<docs_dir>/index.md`, prunes orphaned docs, and idempotently syncs `AGENTS.md`.
* **Built-In Section-Level BM25 Search & Read (`internal/search`)**: Queries wiki sections at zero LLM cost with CamelCase tokenization, provenance parsing (`Module`, `Source Files`, `Depends On`, `Used By`), and source-path boosting.
* **Security Sandbox (`internal/security`, `internal/tools`)**: Enforces symlink-resolved path containment (`SafeResolve`), atomic `O_EXCL` process locking (`.code-reducer/lock`), and atomic temp-file + rename writes (with `fsync` for generated docs).

---

## Quick Start

### Prerequisites

* **Go**: `1.26.11` or compatible Go 1.26+ toolchain (if building from source).
* **Ollama**: Running locally or over HTTP with a completion-capable model pulled (for example, `qwen4:35b-a3b`).
* **Git**: Target directory must be inside a Git work tree when running `generate`.

### 1. Build from Source (or Download Release)

Precompiled binaries are attached to GitHub Releases. To build locally:

```bash
go build -o code-reducer main.go
```

### 2. Configure the Repository

Run the interactive wizard to list installed Ollama models, inspect the chosen model's capabilities/context/sampling profile, and write a minimal `.code-reducer.yaml`:

```bash
./code-reducer setup
```

*(If you run `code-reducer generate` in an interactive terminal without `.code-reducer.yaml` and without `--model`, setup launches automatically.)*

### 3. Generate or Update the Wiki

`generate` is unified and idempotent — run the same command for initial generation and incremental updates:

```bash
./code-reducer generate
```

Pass `--force` to bypass disk cache reads and regenerate all LLM artifacts:

```bash
./code-reducer generate --force
```

### 4. Search, Read & Inspect Cache

```bash
# Search ranked wiki sections with optional source-path boosting
./code-reducer search "ollama parameter discovery" -p internal/ollama -n 5

# Read a full page or extract a specific heading section
./code-reducer read architecture.md
./code-reducer read modules/internal/ollama.md -s "Key Flows & Interactions"
./code-reducer read modules/internal/pipeline.md#public-api

# Inspect or clear the content-addressed disk cache
./code-reducer cache stats
./code-reducer cache clean
```

---

## CLI Command Reference

### Global Persistent Flags

Available across commands:

| Flag | Description |
| :--- | :--- |
| `--model <string>` | Ollama model name (e.g. `qwen4:35b-a3b`) |
| `--ollama-url <string>` | Ollama server URL (default `http://localhost:11434`) |
| `--num-ctx <string>` | Context window size: `auto`, `max`, or a positive integer |
| `--effort <string>` | Synthesis reasoning effort (`off`, `low`, `medium`, `high`, `default`, etc.) |
| `--docs-dir <string>` | Output directory for generated Markdown docs (default `wiki`) |
| `--language <string>` | Target prose language for generated docs (default `English`) |

### Commands

* **`code-reducer setup`**: Lists models via Ollama `/api/tags`, inspects the selected model via `/api/show`, and writes a minimal `.code-reducer.yaml` (`0600`).
* **`code-reducer generate [--force] [--extract-effort <level>]`**: Runs the unified 5-stage pipeline (Stage 0 static analysis through Stage 4 finalization) and prints resolved model parameters, disk cache hit ratios, and Ollama token/throughput telemetry.
  * `--force`: Bypass disk cache reads and regenerate all LLM artifacts (still persists new entries).
  * `--extract-effort <string>`: Override Stage 1 file-extraction reasoning effort (default `off`).
* **`code-reducer search <query> [-p/--path <path>] [-n/--limit <N>]`**: Runs Okapi BM25 search across `<docs_dir>` sections (excluding `index.md` and hidden files), returning ranked `<page>#<anchor>` targets with score, heading, sources, dependencies, and snippet.
* **`code-reducer read <doc_path> [-s/--section <heading-or-slug>]`**: Prints a full wiki page or extracts a specific ATX heading section (accepts either `<page>#<anchor>` or `-s`/`--section`, with or without leading `<docs_dir>/`).
* **`code-reducer cache stats`**: Shows cache directory path, total entry count, byte size, and per-kind breakdown (`file`, `module`, `architecture`, `quickstart`).
* **`code-reducer cache clean`**: Removes all cached artifact blobs under `<repoRoot>/.code-reducer/cache/`.

---

## Configuration (`.code-reducer.yaml` & Environment Variables)

Code-Reducer keeps `.code-reducer.yaml` minimal — built-in prompts are never dumped into user config unless explicitly overridden.

### Minimal Example

```yaml
model: qwen4:35b-a3b
num_ctx: auto
reasoning_effort: low
extract_reasoning_effort: off
docs_dir: wiki
language: English
ignore:
  - examples
  - screenshots
```

See [examples/go/.code-reducer.yaml](examples/go/.code-reducer.yaml) and [examples/terraform/.code-reducer.yaml](examples/terraform/.code-reducer.yaml) for annotated Go and Infrastructure-as-Code examples including optional `sampling`, `extra_instructions`, and `prompts` overrides.

### 4-Tier Precedence Order

```text
CLI Flags  >  Environment Variables  >  .code-reducer.yaml  >  Built-in Defaults
```

| Field (`.code-reducer.yaml`) | CLI Flag | Environment Variable | Default | Notes |
| :--- | :--- | :--- | :--- | :--- |
| `model` | `--model` | `CODE_REDUCER_MODEL` | `""` | Required to run `generate`. |
| `ollama_url` | `--ollama-url` | `CODE_REDUCER_OLLAMA_URL` (`OLLAMA_HOST` fallback) | `http://localhost:11434` | Auto-prepends `http://` for loopback hosts or `https://` for remote hosts when scheme is omitted. |
| `num_ctx` | `--num-ctx` | `CODE_REDUCER_NUM_CTX` | `auto` | `auto` uses Modelfile `num_ctx` or `min(32768, max_context)` (fallback `8192`); also accepts `max` or positive integer. |
| `keep_alive` | — | `CODE_REDUCER_KEEP_ALIVE` | `10m` | Sent on every `/api/chat` request to keep the model warm in memory. |
| `reasoning_effort` | `--effort` | `CODE_REDUCER_REASONING_EFFORT` | `low` | Resolved against `/api/show` `thinking.values` for Stage 2 & Stage 3. |
| `extract_reasoning_effort` | `--extract-effort` (`generate`) | `CODE_REDUCER_EXTRACT_REASONING_EFFORT` | `off` | Resolved for Stage 1 file briefs (only used on oversized modules). |
| `docs_dir` | `--docs-dir` | `CODE_REDUCER_DOCS_DIR` | `wiki` | Output directory relative to repository root. |
| `language` | `--language` | `CODE_REDUCER_LANGUAGE` | `English` | Prose language; code identifiers, paths, flags, and env vars stay verbatim. |
| `ignore` | — | — | `[]` | Deduplicated gitignore patterns merged with `.gitignore` and `docs_dir`. |
| `sampling` | — | — | auto (`/api/show`) | Optional overrides: `temperature`, `top_p`, `top_k`, `min_p`, `presence_penalty`, `repeat_penalty`. |
| `extra_instructions` | — | — | `""` | Optional project-specific guidance appended to the system prompt. |
| `prompts` | — | — | built-in | Optional per-stage overrides: `file_brief`, `module`, `architecture`, `quickstart`. |

---

## Architecture Overview

```mermaid
flowchart TD
    S0["Stage 0: Offline Static Analysis (internal/analyze)"] --> B{"Module fits InputBudget?"}
    B -- No --> S1["Stage 1: Sequential File Briefs (extract_reasoning_effort)"]
    B -- Yes --> S2["Stage 2: Topological Module Docs (reasoning_effort)"]
    S1 --> S2
    S2 --> S3["Stage 3: Global Docs with Shared Prefix (architecture.md → quickstart.md)"]
    S3 --> S4["Stage 4: Render, Finalize Mermaid/Links, Prune, Sync AGENTS.md"]
```

1. **Stage 0 — Offline Static Analysis (`internal/analyze`)**: Discovers non-test source files and root manifests, extracts exported symbols and imports, resolves internal/external dependencies, sorts modules topologically (foundations first, entrypoints last), and builds deterministic `RepoMap`, per-module `StaticFacts`, and `DependencyMermaid`.
2. **Stage 1 — File Briefs (Oversized Modules Only)**: Skipped for modules that fit directly inside `InputBudget`. For oversized modules, splits large files along blank lines and top-level declaration boundaries (`SplitFileStructurally`) and runs all cache-missed briefs consecutively under `extract_reasoning_effort`.
3. **Stage 2 — Module Synthesis**: Runs all cache-missed modules sequentially in topological order under `reasoning_effort`, passing bounded direct-dependency capsules alongside either raw source files (fast path) or Stage 1 briefs. Deterministic rendering prepends `# Module: <path>` + provenance headers and appends the `## Public API` table.
4. **Stage 3 — Global Synthesis**: Builds one byte-identical `GlobalProjectContext` (`RepoMap` + manifests + module capsules) placed first in the user message, then generates `architecture.md` (with the deterministic `## Module Dependency Graph` injected) followed by `quickstart.md` (grounded in manifests and module capsules with a verified `## Task Routing` table).
5. **Stage 4 — Deterministic Assembly & Finalizer**: Generates deterministic `index.md`, sanitizes/validates Mermaid blocks, verifies/normalizes internal Markdown links, writes all files atomically, prunes orphaned docs and legacy `.metadata.json`/`.lock` files, and updates the `<!-- code-reducer:start --> ... <!-- code-reducer:end -->` block in `AGENTS.md`.

### Runtime State & Security Sandbox

* **Content-Addressed Cache**: `<repoRoot>/.code-reducer/cache/<sha256>.json` (`0600`), written atomically after every completed LLM artifact.
* **Process Lock**: `<repoRoot>/.code-reducer/lock` (`0600`, `O_CREATE|O_EXCL` with PID). `.code-reducer/` is automatically added to `.gitignore`.
* **Containment**: All repository reads/writes resolve through `security.SafeResolve`, evaluating symlinks on existing ancestors to block path traversal.

---

## Generated Documentation

Inspect the live documentation generated by Code-Reducer for this repository in [wiki/](wiki/):

* **Documentation Index**: [wiki/index.md](wiki/index.md) — Module map, stats, and deterministic dependency graph.
* **System Blueprint**: [wiki/architecture.md](wiki/architecture.md) — System overview, module boundaries, end-to-end workflows, and cross-cutting invariants.
* **Developer Quickstart**: [wiki/quickstart.md](wiki/quickstart.md) — Prerequisites, build/test/lint commands, configuration, CLI surface, and Task Routing table.
* **Module Documentation**: Flat module pages under [wiki/modules/](wiki/modules/):
  * [modules/root.md](wiki/modules/root.md) — Binary entrypoint (`main.go`).
  * [modules/cmd.md](wiki/modules/cmd.md) — Cobra CLI commands (`root`, `setup`, `generate`, `search`, `read`, `cache`).
  * [modules/internal/analyze.md](wiki/modules/internal/analyze.md) — Static discovery, Go AST & polyglot extraction, dependency graph, and topological ordering.
  * [modules/internal/cache.md](wiki/modules/internal/cache.md) — Content-addressed disk store and Merkle key builders.
  * [modules/internal/config.md](wiki/modules/internal/config.md) — 4-tier configuration schema, YAML I/O, and resolution.
  * [modules/internal/ollama.md](wiki/modules/internal/ollama.md) — `/api/show` introspection, thinking resolution, streaming `/api/chat`, and token telemetry.
  * [modules/internal/pipeline.md](wiki/modules/internal/pipeline.md) — KV-cache-optimal prompts, token budgeting, deterministic rendering, finalizer, and 5-stage runner.
  * [modules/internal/search.md](wiki/modules/internal/search.md) — Section-level Okapi BM25 search and safe anchor reader.
  * [modules/internal/security.md](wiki/modules/internal/security.md) — Symlink-safe path resolution and atomic process locking.
  * [modules/internal/tools.md](wiki/modules/internal/tools.md) — Atomic file I/O, `.gitignore` utilities, Git checks, and Markdown fence/heading helpers.

---

## License

This project is licensed under the MIT License. See [LICENSE](LICENSE) for details.
