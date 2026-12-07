# Module: internal/tools

> **Module:** `internal/tools` | **Source Files:** `file_tools.go`, `git_tools.go`, `markdown.go`
> **Depends On:** [`internal/security`](security.md) | **Used By:** [`cmd`](../cmd.md), [`internal/analyze`](analyze.md), [`internal/pipeline`](pipeline.md), [`internal/search`](search.md)

## Purpose & Responsibilities

`internal/tools` is the process-boundary primitive layer of the repository. It concentrates every interaction that escapes the module graph — raw filesystem access, subprocess invocation of `git`, and Markdown syntax recognition — behind one small package so that consumers in `cmd`, `internal/analyze`, `internal/pipeline`, and `internal/search` never assemble paths, spawn binaries, or scan for fence markers inline.

Two distinct responsibilities live here:

- **Contained I/O** (`file_tools.go`, `git_tools.go`): path resolution delegated to `internal/security`, atomic persistence, `.gitignore` reading/patching, and repository verification.
- **Markdown structure** (`markdown.go`): a line-oriented scanner that recognizes fenced code blocks and ATX headings and derives GitHub-style anchors — syntax knowledge that `internal/analyze` and `internal/pipeline` need in order to slice and emit documents.

The package is the choke point where containment is enforced: every repository-relative entry point funnels through `security.SafeResolve` exactly once, and the resulting sentinel errors propagate unchanged to callers.

## Key Flows & Interactions

The containment funnel is the module's most important contract. `FileExistsSafely`, `RemoveFileSafely`, `ReadFileSafely`, and `WriteFileSafely` all take the `(repoRoot, relPath)` pair, resolve before touching the OS, and hand the resolved absolute path straight to the standard library. Callers can therefore test for escape attempts with `errors.Is(err, security.ErrPathTraversal)` without re-deriving anything.

The write path is the only multi-stage flow, and its ordering is load-bearing:

```mermaid
flowchart TD
  caller["caller"] -->|"WriteFileSafely(repoRoot, relPath)"| resolve["security.SafeResolve"]
  resolve -->|"ErrPathTraversal"| fail["caller error"]
  resolve -->|"safe path"| atomic["WriteFileAtomic"]
  atomic --> mk["os.MkdirAll(dir, 0755)"]
  mk --> tmp["os.CreateTemp in the same directory"]
  tmp --> sync["write, Sync, Close"]
  sync --> chm["os.Chmod(defaultFilePerm)"]
  chm --> rnm["os.Rename into place"]
```

`WriteFileAtomic` also serves as the persistence primitive for `EnsureGitignoreEntry`, so a `.gitignore` patch never leaves a half-written file behind.

The `.gitignore` flow has three cooperating steps: `EnsureGitignoreEntry` appends a missing entry (idempotently), `LoadGitignore` returns the file's active non-comment pattern lines, and `LoadGitignoreMatcher` compiles those lines together with caller-supplied `extraPatterns` through `ignore.CompileIgnoreLines`. `LoadGitignore` maps a missing `.gitignore` to `(nil, nil)` so that "no ignore file" is an empty pattern set rather than an error condition.

`VerifyGitRepo` shells out with `exec.Command("git", "--no-pager", "rev-parse", "--is-inside-work-tree")`, sets `cmd.Dir = repoRoot`, and folds `git`'s own `stderr` into the returned error, preserving upstream diagnostics for the operator.

In the Markdown flow, a consumer establishes fence state with `ParseFenceOpen` (fence character, fence length, info string), consumes lines until `IsFenceClose` matches, and converts heading text into anchors via `ParseATXHeading` → `SlugifyHeading` → `NextHeadingAnchor`, with `TruncateRunes` available as the rune-safe cap for display strings.

## Design Decisions, Invariants & Gotchas

- **Two tiers of file API, deliberately.** The `(repoRoot, relPath)` tier applies `security.SafeResolve`; `ReadFile` and `WriteFileAtomic` accept a resolved path as given. The raw tier exists because atomic write is a storage primitive that must also serve paths already produced by `SafeResolve`; a caller invoking it directly owns containment for that path.
- **Atomicity requires same-directory temporaries.** `os.CreateTemp` is created inside `filepath.Dir(path)` so the final `os.Rename` stays within one filesystem. `Sync` precedes `Close`, `Chmod(defaultFilePerm)` normalizes permissions against the ambient umask, and a `success` flag plus `defer` removes the temporary file on any early return — a failure therefore leaves the pre-existing target intact.
- **`.gitignore` mutation is append-only and trailing-slash tolerant.** `EnsureGitignoreEntry` compares entries after trimming whitespace and a trailing `/`, so `foo/` and `foo` are recognized as the same rule, and it inserts a leading newline when the existing file lacks one. Deduplication is per-line and exact otherwise, so distinct gitignore forms such as `**/foo` versus `foo` are treated as separate rules.
- **`LoadGitignore` reads a single file.** Only `<repoRoot>/.gitignore` is parsed; blank and `#`-prefixed lines are dropped, and pattern semantics (negation, escaping, matching order) are left entirely to the `ignore.GitIgnore` compiler. In `LoadGitignoreMatcher`, file patterns precede `extraPatterns`, so caller-supplied patterns occupy the later positions in the compiled matcher.
- **Fence handling is caller-owned state.** `ParseFenceOpen` requires at least three fence characters and rejects backtick openers whose info string contains a backtick; `IsFenceClose` accepts any run of the same character whose length is at least the opening count, matching the CommonMark rule that a closing fence may be longer than its opener.
- **ATX parsing follows the spec's whitespace rule.** `ParseATXHeading` accepts levels 1–6 and requires a space or tab immediately after the `#` run, so `#Heading` is not a heading; a trailing closing sequence of hashes is stripped before the title is trimmed.
- **Anchors depend on shared, per-document state.** `SlugifyHeading` keeps Unicode letters, marks, and digits plus `_` and `-`, and emits one `-` per space rune. `NextHeadingAnchor` mutates the `seenCounts` map it is given; that map must live for the whole document render or duplicate-suffix numbering restarts. An empty slug yields `""`, signalling that the heading contributes no anchor.
- **`TruncateRunes` counts runes and reserves three for the ellipsis**, trimming trailing whitespace from the cut prefix. `maxRunes` values below 3 index `runes[:maxRunes-3]` and panic, so callers must clamp to at least 3.

## Component Roles

- `file_tools.go`: The contained-filesystem surface — the `(repoRoot, relPath)` helpers built on `security.SafeResolve`, `WriteFileAtomic` as the temp-file-plus-rename persistence primitive with `defaultDirPerm`/`defaultFilePerm`, and the `.gitignore` trio `EnsureGitignoreEntry`, `LoadGitignore`, `LoadGitignoreMatcher`.
- `git_tools.go`: The sole subprocess boundary; `VerifyGitRepo` runs `git --no-pager rev-parse --is-inside-work-tree` in `repoRoot` and reports failure with `git`'s captured `stderr`.
- `markdown.go`: The line-oriented Markdown scanner — `ParseFenceOpen`/`IsFenceClose` for fenced code blocks, `ParseATXHeading`/`SlugifyHeading`/`NextHeadingAnchor` for heading anchors, and `TruncateRunes` for rune-safe truncation.

## Public API

| Symbol | Kind | Signature | Source |
| --- | --- | --- | --- |
| `FileExistsSafely` | func | `func FileExistsSafely(repoRoot, relPath string) bool` | `file_tools.go:20` |
| `RemoveFileSafely` | func | `func RemoveFileSafely(repoRoot, relPath string) error` | `file_tools.go:30` |
| `ReadFileSafely` | func | `func ReadFileSafely(repoRoot, relPath string) ([]byte, error)` | `file_tools.go:42` |
| `ReadFile` | func | `func ReadFile(path string) (string, error)` | `file_tools.go:51` |
| `WriteFileAtomic` | func | `func WriteFileAtomic(path string, data []byte) error` | `file_tools.go:60` |
| `WriteFileSafely` | func | `func WriteFileSafely(repoRoot, relPath string, content []byte) error` | `file_tools.go:101` |
| `EnsureGitignoreEntry` | func | `func EnsureGitignoreEntry(repoRoot, entry string) error` | `file_tools.go:110` |
| `LoadGitignore` | func | `func LoadGitignore(repoRoot string) ([]string, error)` | `file_tools.go:142` |
| `LoadGitignoreMatcher` | func | `func LoadGitignoreMatcher(repoRoot string, extraPatterns ...string) (*ignore.GitIgnore, error)` | `file_tools.go:163` |
| `VerifyGitRepo` | func | `func VerifyGitRepo(repoRoot string) error` | `git_tools.go:11` |
| `ParseFenceOpen` | func | `func ParseFenceOpen(line string) (char byte, count int, info string, ok bool)` | `markdown.go:11` |
| `IsFenceClose` | func | `func IsFenceClose(line string, fenceChar byte, fenceCount int) bool` | `markdown.go:35` |
| `ParseATXHeading` | func | `func ParseATXHeading(line string) (level int, title string, ok bool)` | `markdown.go:49` |
| `SlugifyHeading` | func | `func SlugifyHeading(text string) string` | `markdown.go:69` |
| `NextHeadingAnchor` | func | `func NextHeadingAnchor(title string, seenCounts map[string]int) string` | `markdown.go:84` |
| `TruncateRunes` | func | `func TruncateRunes(s string, maxRunes int) string` | `markdown.go:98` |
