# code-reducer Documentation

> **Modules:** 10 | **Source Files:** 29 | **Test Files:** 10 | **Module Root:** `github.com/arrase/code-reducer`

- [System Architecture](architecture.md) — System overview, module boundaries, end-to-end workflows, and invariants.
- [Developer Quickstart](quickstart.md) — Prerequisites, build/test/lint commands, configuration, CLI surface, and task routing.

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

## Modules

| Module | Purpose | Files | Dependencies | Doc |
| --- | --- | --- | --- | --- |
| `.` | The root module is the process bootstrap for `code-reducer`: its single responsibility is to translate a Go program lifecycle into an OS process lifecycle. It hands control to the Cobra root command exported by `cmd.R... | `main.go` | `cmd` | [modules/root.md](modules/root.md) |
| `cmd` | `cmd` is the process entry-point adapter: it is the only package that knows about the command-line surface of `code-reducer`, and the only package that binds human input (flags, stdin prompts) to the domain types of e... | `cache.go`, `generate.go`, `read.go`, `root.go`, `search.go`, `setup.go` | `internal/cache`, `internal/config`, `internal/ollama`, `internal/pipeline`, `internal/search`, `internal/security`, `internal/tools` | [modules/cmd.md](modules/cmd.md) |
| `internal/analyze` | `internal/analyze` is the repository's static comprehension stage: it turns an on-disk working tree into a single immutable value, `*RepoSnapshot`, that downstream stages can render into prompt material without touchi... | `discover.go`, `extract_generic.go`, `extract_go.go`, `graph.go`, `types.go` | `internal/security`, `internal/tools` | [modules/internal/analyze.md](modules/internal/analyze.md) |
| `internal/cache` | `internal/cache` is the persistence layer for generated artifacts. It provides two things: a deterministic **key derivation** scheme (`keys.go`) that turns every semantically relevant input of a generation run into a... | `cache.go`, `keys.go` | — | [modules/internal/cache.md](modules/internal/cache.md) |
| `internal/config` | `internal/config` is the single authority for *which* run parameters the rest of `code-reducer` uses. It owns the on-disk configuration document (`.code-reducer.yaml`, named by `ConfigFileName`), the schema of `Config... | `config.go`, `io.go`, `resolve.go` | `internal/ollama` | [modules/internal/config.md](modules/internal/config.md) |
| `internal/ollama` | `internal/ollama` is the transport and capability-introspection boundary for the Ollama HTTP API. It has two halves that are deliberately kept independent: | `client.go`, `metadata.go` | — | [modules/internal/ollama.md](modules/internal/ollama.md) |
| `internal/pipeline` | `internal/pipeline` is the generation core of `code-reducer`: it is the only package that turns a static `*analyze.RepoSnapshot` into the Markdown wiki that ships to users. Everything upstream (`internal/analyze`, `in... | `budget.go`, `finalize.go`, `prompts.go`, `render.go`, `runner.go` | `internal/analyze`, `internal/cache`, `internal/config`, `internal/ollama`, `internal/security`, `internal/tools` | [modules/internal/pipeline.md](modules/internal/pipeline.md) |
| `internal/search` | `internal/search` is the repository's in-process full-text retrieval layer over the generated Markdown documentation tree. It turns a free-form query into a ranked list of documentation *sections*, and turns a `page.m... | `search.go` | `internal/security`, `internal/tools` | [modules/internal/search.md](modules/internal/search.md) |
| `internal/security` | `internal/security` is the module's containment boundary. It owns two responsibilities that every other package must delegate to rather than reimplement: mapping caller-supplied paths into a form that is guaranteed to... | `security.go` | — | [modules/internal/security.md](modules/internal/security.md) |
| `internal/tools` | `internal/tools` is the process-boundary primitive layer of the repository. It concentrates every interaction that escapes the module graph — raw filesystem access, subprocess invocation of `git`, and Markdown syntax... | `file_tools.go`, `git_tools.go`, `markdown.go` | `internal/security` | [modules/internal/tools.md](modules/internal/tools.md) |
