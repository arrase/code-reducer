# Architecture & 5-Stage Pipeline

Code-Reducer separates deterministic static analysis from semantic LLM synthesis. Rather than asking a local model to guess exports, imports, and project layout one file at a time, Stage 0 computes exact repository ground truth offline and passes structured facts to a sequential, KV-cache-friendly LLM pipeline.

---

## High-Level Pipeline

```mermaid
flowchart TD
    S0["Stage 0: Offline Static Analysis (internal/analyze)"] --> Budget{"Module fits InputBudget?"}
    Budget -- No --> S1["Stage 1: Sequential File Briefs (extract_reasoning_effort)"]
    Budget -- Yes --> S2["Stage 2: Topological Module Docs (reasoning_effort)"]
    S1 --> S2
    S2 --> S3["Stage 3: Global Docs (architecture.md → quickstart.md)"]
    S3 --> S4["Stage 4: Render, Finalize Mermaid/Links, Prune, Sync AGENTS.md"]
```

---

## Stage 0: Offline Static Analysis (`internal/analyze`)

Before opening any network connection to Ollama, `analyze.Analyze` builds a deterministic `*RepoSnapshot`:

- **Source & Manifest Discovery**: Walks the repository respecting `.gitignore`, `ignore` patterns, `docs_dir`, and built-in ignore directories (`.git`, `.code-reducer`, `node_modules`, `vendor`, `gh-pages`, etc.). Captures root build/CI manifests (`go.mod`, `Makefile`, `Dockerfile`, `package.json`, `pyproject.toml`, `Cargo.toml`, `.golangci.yml`, `.github/workflows/*.yml`, capped at 8 KB each). Skips empty container directories and test-only directories (tracking `TestFileCount` per module).
- **AST & Polyglot Extraction**: Uses Go's stdlib `go/parser` + `go/ast` for Go packages and lightweight extractors for Python, JS/TS, Rust, and Terraform/HCL to record imports, exported symbols (`Kind`, `Signature`, `File`, `Line`), and compact file outlines.
- **Dependency Graph & Topological Order**: Resolves internal module dependencies (`DependsOn`, `UsedBy`) and external dependencies, orders modules deterministically via Kahn topological sort (foundations first, entrypoints last, with deterministic cycle breaking), and builds `RepoMap`, per-module `StaticFacts`, and the deterministic `flowchart LR` `DependencyMermaid`.
- **Flat Wiki Mapping**: Maps repository root `.` to `modules/root.md` and every non-root module `<dir>` to `modules/<dir>.md`.

---

## Stage 1: Structural File Briefs (Oversized Modules Only)

For each module, the runner checks whether raw source files + `StaticFacts` + bounded direct-dependency capsules fit inside `InputBudget`. Modules that fit skip Stage 1 completely.

Only oversized modules enter Stage 1:
- Runs all cache-missed files consecutively under `extract_reasoning_effort` (default `off`).
- Splits oversized single files along blank lines and top-level declaration boundaries (`SplitFileStructurally`), prepending a compact static outline on multi-chunk splits and consolidating chunk briefs into one structured brief (`Role`, `Key Mechanics`, `Invariants & Gotchas`, `Collaborators`).
- Persists each completed brief immediately via `cache.Store.Put`.

---

## Stage 2: Topological Module Synthesis

Synthesizes every module sequentially in topological order under `reasoning_effort` (default `low`):
- Uses a single shared prefix (`ModulePrompt + RepoMap`) followed by `\n---\n` + `StaticFacts` + bounded direct-dependency capsules (`1500` runes) + either raw source files (fast path) or Stage 1 briefs.
- Enforces fixed H2 sections (`Purpose & Responsibilities`, `Key Flows & Interactions`, `Design Decisions, Invariants & Gotchas`, `Component Roles`).
- `RenderModuleDoc` deterministically injects `# Module: <path>`, provenance headers (`> **Module:** ... | **Source Files:** ...` and `> **Depends On:** ... | **Used By:** ...` with relative links), strips accidental duplicate H1/`## Public API` sections, and renders the deterministic `## Public API` table using CommonMark-safe `inlineCode()` backtick fences.

---

## Stage 3: Global Synthesis (`architecture.md` & `quickstart.md`)

Builds ONE byte-identical `GlobalProjectContext` (`RepoMap` + project manifests + `4200`-rune module capsules preserving full `Component Roles`, `Key Symbols`, `Key Flows`, and `Invariants`).

- Both `architecture.md` and `quickstart.md` share the exact same `SystemPrompt`, `think` level, and leading `GlobalProjectContext + "\n---\n"` prefix, with only the task prompt appended at the very end for maximum Ollama KV/SSM prefix reuse.
- `RenderArchitectureDoc` injects the deterministic `## Module Dependency Graph` from `snapshot.DependencyMermaid`.
- `quickstart.md` grounds prerequisites, build/test/lint commands, CLI flags, environment variables, and the `| Task | Source Files | Module Doc |` routing table directly in the manifests and module capsules.

---

## Stage 4: Deterministic Finalizer & `AGENTS.md` Sync

- **Deterministic Index (`RenderIndexDoc`)**: Renders `<docs_dir>/index.md` with repo stats, `DependencyMermaid`, and the sorted module table.
- **Slim Finalizer (`FinalizeMarkdown`)**:
  - Fence-aware Mermaid sanitizer/validator: verifies headers and block balance, quotes node labels with special characters, escapes `<`/`>` to `&lt;`/`&gt;`, rewrites bare `end` node IDs safely, and drops unfixable broken Mermaid blocks.
  - Fence- and inline-code-aware internal link verifier/normalizer: fixes wrong relative paths (e.g. legacy `README.md` targets or leading `wiki/` prefixes) and strips unresolvable internal links to plain labels.
- **Orphan Pruning (`PruneDocs`)**: Removes stale `.md` files and empty subdirectories under `<docs_dir>/modules/`, plus legacy `.metadata.json` and `.lock` files.
- **Idempotent `AGENTS.md` Sync (`SyncAgentsMD`)**: Updates only the `<!-- code-reducer:start --> ... <!-- code-reducer:end -->` block, preserving custom instructions outside the markers.

---

## Pure-Go BM25 Search & Section Reader (`internal/search`)

- Indexes all `.md` files under `<docs_dir>` (excluding `index.md` and hidden files) at H2 section granularity (H3 fallback when no H2 exists), using fence-aware heading parsing and skipping provenance headers (and fenced code blocks during snippet extraction).
- Parses both `> **Module:** ... | **Source Files:** ...` and `> **Depends On:** ... | **Used By:** ...` headers and infers module paths from flat `modules/<path>.md` filenames.
- Tokenizes with CamelCase/acronym splitting and scores via Okapi BM25 ($k_1 = 1.2$, $b = 0.75$) with title weight `3.0`, source provenance weight `2.0`, body weight `1.0`, multi-term coverage bonus, and a `2.0x` boost for `--path`/`-p` hints.
- `ReadWikiSection` reads full pages or extracts sections by `#anchor` (or `-s`/`--section` via `SlugifyHeading`) inside `security.SafeResolve` bounds.
