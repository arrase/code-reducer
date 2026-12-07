# Module: internal/analyze

> **Module:** `internal/analyze` | **Source Files:** `discover.go`, `extract_generic.go`, `extract_go.go`, `graph.go`, `types.go`
> **Depends On:** [`internal/security`](security.md), [`internal/tools`](tools.md) | **Used By:** [`internal/pipeline`](pipeline.md)

## Purpose & Responsibilities

`internal/analyze` is the repository's static comprehension stage: it turns an on-disk working tree into a single immutable value, `*RepoSnapshot`, that downstream stages can render into prompt material without touching the filesystem again. `Analyze(repoRoot, docsDir, extraIgnore)` is the whole exported entrypoint; every other symbol in the package exists to shape that one call's output.

The module owns three conceptual layers that are deliberately kept in separate files:

1. **Admission control** — deciding which paths in the tree are source at all (`discover.go`): directory pruning, ignore matching, binary and lockfile rejection, language attribution.
2. **Symbol extraction** — turning accepted file bytes into `Symbol`/`FileInfo` records, with a real parser for Go and a line-oriented regex strategy for other languages.
3. **Graph construction and rendering** — deriving `DependsOn`/`UsedBy` from import strings, ordering modules, and emitting the `StaticFacts`, `RepoMap`, and `DependencyMermaid` text blobs that land in generated documentation.

## Key Flows & Interactions

```mermaid
flowchart TD
  A["Analyze(repoRoot, docsDir, extraIgnore)"] --> B["discoverManifests: rootManifestNames, go.mod module path, .github/workflows"]
  B --> C["tools.LoadGitignoreMatcher over repoRoot plus docs and extra ignore lines"]
  C --> D["filepath.WalkDir admission filters"]
  D --> E["extractFile: extractGoFile via go/ast or extractGenericFile via regex"]
  E --> F["buildModules: one Module per directory, PublicSymbols merged and sorted"]
  F --> G["buildGraph: resolveDependencies, topoSortModules, StaticFacts, RepoMap, Mermaid"]
  G --> H["RepoSnapshot handed to internal/pipeline"]
```

Admission is a chain of independent predicates applied in order during the walk: a directory is pruned by `shouldSkipDir` (hard-coded `defaultIgnoreDirs`, any dot-prefixed directory, `*.egg-info`, the generated docs directory, then the gitignore matcher), and each file is discarded if it is not a regular file, is dot-prefixed, matches the matcher, is listed in `skippedCodeFileNames`/`skippedCodeExtensions`, is detected as binary by `isBinaryContent` (a NUL byte inside the first 512 bytes), or is empty after trimming. Test files short-circuit before reading and only increment a per-directory counter, so `Module.TestFileCount` is a count, never content.

Extraction is dispatched on the `Language` string produced by `detectLanguage`. `extract_go.go` parses with `go/parser` and walks the AST, keeping only `ast.IsExported` identifiers and rendering signatures through `go/printer` and `collapseSpaces`. `extract_generic.go` dispatches python / javascript+typescript / rust / terraform+hcl onto per-language regex sets; unrecognised languages produce a `FileInfo` with no imports and no symbols but still contribute line counts and outline.

Dependency edges are inferred purely from the `Imports` slice. `resolveInternalImport` translates an import string into a module path in a language-specific way: Go strips the `go.mod` module prefix discovered in `discoverManifests`; JavaScript/TypeScript/Terraform/HCL resolve only `./`- and `../`-prefixed specifiers; Python maps dotted names (and leading-dot relative forms) onto slash paths. Anything that resolves to the importing module's own path is dropped, and unmatched imports fall through to `classifyExternalImport`. Because edges are one-directional here, `UsedBy` is the reverse projection built during the same pass.

## Design Decisions, Invariants & Gotchas

- **A directory *is* a module.** `buildModules` keys modules by the slash-relative path of the directory that holds non-test source, so there is no package-declaration discovery step for non-Go languages. `Module.Path` values are therefore always directory paths (`"."` for the root), never Go import paths, and `Module.DocPath` is derived mechanically by `moduleDocPath`. A directory whose Go files are unparseable still yields a module — `extractGoFile` returns `""` on `parser.ParseFile` failure and the walk continues, which means a syntax error degrades to missing symbols rather than a failed run.
- **Determinism is load-bearing, not cosmetic.** Directory iteration order, file order, `PublicSymbols` order, `DependsOn`/`UsedBy`, and module order are all explicitly sorted, and every derived text block is hashed (`StaticFactsHash`, `RepoMapHash`, `ManifestsHash`, `FileInfo.ContentHash`, `FileInfo.OutlineHash`). These hashes are the cache identity consumed by `internal/cache` and `internal/pipeline`; changing an ordering rule silently invalidates every cached document, so ordering edits are behaviour changes.
- **Line-ending normalisation happens before any hashing.** `normalizeLineEndings` folds `\r\n` to `\n` at the point content is read, so `ContentHash` and the derived hashes are stable across checkout platforms.
- **Truncation caps are part of the contract.** `maxStructFields`, `maxInterfaceMethods`, `maxLiteralRunes`, and `maxDocRunes` bound `extract_go.go`; `maxManifestBytes` bounds `readManifest`; `maxRepoMapFilesPerModule` bounds `formatRepoMap`. Overflow is reported inline as `... (+N more)`, so consumers should treat these fields as summaries, not complete data.
- **`Symbol.File` holds `BaseName`, not a path.** Two files with the same basename in different directories are indistinguishable at the `Symbol` level; disambiguation must go through the owning `FileInfo`/`Module`.
- **`ModuleName` inference has a fallback order.** `pkgNameByDir` keeps the first non-empty Go package name seen for a directory; if none appears, `Module.PackageName` falls back to the directory base, or to the repo name for `"."`.
- **The docs directory is excluded by construction.** `Analyze` folds `docsDir` into the ignore lines so that a previous run's generated Markdown cannot feed back into the next run's analysis. `extraIgnore` is appended after it, giving callers a way to widen, not override, that exclusion.
- **Cycles are tolerated, not rejected.** `topoSortModules` picks the alphabetically lowest ready node, and when nothing is ready falls back to `pickCycleBreaker` (lowest `inDegree`, then lowest path) so a cyclic import graph produces a stable ordering instead of a hang or an error.
- **Manifest discovery is a fixed allowlist.** `discoverManifests` reads only `rootManifestNames` plus YAML files under `.github/workflows`; `ModuleRoot` is populated exclusively from a `module ` directive in `go.mod`, so a non-Go repository yields `ModuleRoot == ""` and every Go-style internal import resolution is skipped.
- **`buildDependencyMermaid` returns an empty string** when there are no internal edges — treat empty as "no graph", not as a formatting error.

## Component Roles

- `discover.go`: The orchestration entrypoint and admission policy — `Analyze` drives manifest discovery, gitignore matching, the `filepath.WalkDir` traversal, and module assembly, while the package-level lookup tables (`defaultIgnoreDirs`, `rootManifestNames`, `skippedCodeFileNames`, `skippedCodeExtensions`, `languageByExt`, `testFileSuffixes`) encode the classification rules.
- `types.go`: The snapshot data model (`Symbol`, `FileInfo`, `Module`, `Manifest`, `RepoSnapshot`) plus the shared hashing primitives `sha256Hex`/`hashParts` and `buildFileOutline`, which every other file relies on for per-file metadata and cache-stable digests.
- `extract_go.go`: The only parser-backed extractor — `extractGoFile` parses with `go/parser` and renders exported function, method, type, const, and var signatures via `go/printer`, applying the field/method/literal/doc truncation caps.
- `extract_generic.go`: The line-oriented regex extractor for python, javascript, typescript, rust, terraform, and hcl, filling `FileInfo.Imports` and `FileInfo.Symbols` without any real parser.
- `graph.go`: The graph and rendering layer — `buildGraph` derives `DependsOn`/`UsedBy`/`ExternalDeps` from import strings, topologically orders modules, and produces the `StaticFacts`, `RepoMap`, and `DependencyMermaid` text blocks consumed by `internal/pipeline`.

## Public API

| Symbol | Kind | Signature | Source |
| --- | --- | --- | --- |
| `Analyze` | func | `func Analyze(repoRoot, docsDir string, extraIgnore []string) (*RepoSnapshot, error)` | `discover.go:156` |
| `Symbol` | struct | `type Symbol struct { Name string; Kind string; Signature string; File string; Line int; Doc string }` | `types.go:11` |
| `FileInfo` | struct | `type FileInfo struct { RelPath string; BaseName string; Language string; Content string; ContentHash string; LineCount int; ... (+4 more) }` | `types.go:21` |
| `Module` | struct | `type Module struct { Path string; DocPath string; PackageName string; Files []FileInfo; TestFileCount int; DependsOn []string; ... (+6 more) }` | `types.go:35` |
| `Manifest` | struct | `type Manifest struct { RelPath string; Content string }` | `types.go:51` |
| `RepoSnapshot` | struct | `type RepoSnapshot struct { RepoName string; ModuleRoot string; Modules []*Module; ModuleByPath map[string]*Module; Manifests []Manifest; RepoMap string; ... (+3 more) }` | `types.go:57` |
