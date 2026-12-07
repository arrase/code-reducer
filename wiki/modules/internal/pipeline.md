# Module: internal/pipeline

> **Module:** `internal/pipeline` | **Source Files:** `budget.go`, `finalize.go`, `prompts.go`, `render.go`, `runner.go`
> **Depends On:** [`internal/analyze`](analyze.md), [`internal/cache`](cache.md), [`internal/config`](config.md), [`internal/ollama`](ollama.md), [`internal/security`](security.md), [`internal/tools`](tools.md) | **Used By:** [`cmd`](../cmd.md)

## Purpose & Responsibilities

`internal/pipeline` is the generation core of `code-reducer`: it is the only package that turns a static `*analyze.RepoSnapshot` into the Markdown wiki that ships to users. Everything upstream (`internal/analyze`, `internal/tools`, `internal/security`) produces *facts*; everything downstream (`cmd`) merely prints `RunResult`. The pipeline is where facts become prose, and it owns four distinct kinds of responsibility that are deliberately kept in separate files:

- **Capacity accounting** (`budget.go`) — deciding how much of the model's context window is actually available for payload, and how to cut oversized inputs along semantically meaningful boundaries.
- **Prompt shape** (`prompts.go`) — assembling byte-stable user messages so repeated prefixes amortize in the runtime KV cache.
- **Document assembly** (`render.go`) — merging deterministic structural data with LLM narrative into module docs, architecture, quickstart, index, and `AGENTS.md`.
- **Orchestration and post-processing** (`runner.go`, `finalize.go`) — stage ordering, cache-key composition, link/mermaid sanitization, and filesystem commit.

The single entrypoint is `Run(ctx, RunOptions) (*RunResult, error)`. `RunOptions` is the whole configuration surface: `RepoRoot`, `Config`, `Force`, `Out`, `Profile`, and `Client`. Injecting `Client` and `Profile` is the supported seam for tests and alternative runtimes — when both are supplied, Ollama inspection and client construction are skipped entirely.

## Key Flows & Interactions

`Run` executes a staged pipeline in which each stage's output constrains the next. Stage 0 delegates entirely to `internal/analyze`; stages 1–3 are LLM rounds; stage 4 is deterministic.

```mermaid
flowchart TD
  R["Run(ctx, opts RunOptions)"] --> S0["Stage 0: snapshot from analyze"]
  S0 --> B["budget: InputBudget against profile.NumCtx"]
  B --> S1["Stage 1: file briefs, oversized modules only"]
  S1 --> S2["Stage 2: module docs in snapshot.Modules order"]
  S2 --> S3["Stage 3: architecture and quickstart"]
  S3 --> S4["Stage 4: finalize, prune, SyncAgentsMD"]
```

**Budget gating drives conditional work.** `InputBudget` subtracts output reservation, system prompt tokens, static prefix tokens, and a safety margin from `profile.NumCtx`, clamped at zero. `ModuleFitsDirectly` is asked per module: if a module's combined source plus dependency-summary overhead fits, its Stage 1 file-brief round is skipped and the module goes straight to synthesis. Only modules flagged as oversized enter the file-brief path, which itself may fan out — `SplitFileStructurally` produces N chunks, each briefed, then `BuildFileConsolidationUserMessage` merges the chunk briefs in one final call. This compress-then-merge shape means one oversized file costs N+1 calls but still lands inside the context window.

**Dependency capsules propagate forward through stage 2.** As each module's doc is synthesized, it is compressed via `ExtractModuleCapsule` into a bounded plain-text capsule. Those capsules become the `depSummaries` argument for later modules, so a module synthesized after its dependencies can reference their prose rather than their raw source. `useRawSource` in `BuildModuleUserMessage` is the budget-driven switch between embedding fenced source and injecting briefs.

**Prompt assembly is prefix-first.** `FileBriefPrefix`, `ModulePrefix`, `BuildGlobalProjectContext`, and `BuildFileBriefUserMessage` all put static, run-invariant material (repo map, static facts, outline) at the front of the message. Prompt bodies resolve through `resolvePrompt` with a two-level fallback: user override from `config.PromptOverrides`, then the compiled-in `Default*Prompt` constants.

**Reasoning depth is asymmetric on purpose.** `profile.ResolveThink` is consulted separately for extraction (`ExtractReasoningEffort`) and synthesis (`ReasoningEffort`), producing `ExtractThink` and `SynthThink` values reported on `RunResult`. Compression tasks get cheaper reasoning than generation tasks.

**Stage 4 is where output quality is enforced structurally.** `FinalizeMarkdown` rewrites internal cross-document links against the `validDocs` set, falling back through `snapshot.ModuleByPath` to canonicalize paths, and collapsing unresolvable relative links to their label text. It also validates Mermaid blocks by header keyword and balanced depth. `PruneDocs` then deletes any `.md` under `<docsDir>/modules/` that is not in `validDocs`, removes emptied directories bottom-up, and clears legacy `.metadata.json`/`.lock` artifacts — `validDocs` is the sole authority on what survives. `SyncAgentsMD` splices generated content into `AGENTS.md` between HTML comment markers, preserving surrounding user-authored text.

## Design Decisions, Invariants & Gotchas

- **Stage 2 depends on `snapshot.Modules` being topologically ordered.** Capsule propagation only fills `depSummaries` for dependencies that have already been visited. If the snapshot slice were unordered, later-appearing dependencies would yield empty capsules and dependency-aware synthesis would silently degrade rather than fail.
- **Cache keys cascade, so invalidation is transitive but total.** Every key composites the runtime key, a prompt hash, the think-mode string, and content/outline hashes. `SchemaVersion = "v2"` is inside the runtime key, so bumping it invalidates file briefs, module bodies, architecture, and quickstart entries in one move. That is intended: a schema bump forces a full re-generation rather than a partially stale wiki.
- **Prompt builders must be byte-deterministic.** Map iteration order, timestamps, or any nondeterminism in `prompts.go` would break prefix reuse and defeat the caching the layout is designed around. This is a contract, not an incidental property.
- **The default prompt constants encode the output contract.** The H2 section ordering implied by `DefaultModulePrompt` and friends is what `cleanLLMBody`, `ExtractModulePurpose`, and `ExtractModuleCapsule` key off of. Changing a prompt without updating the corresponding extractor breaks extraction silently.
- **Token estimates are heuristic by design.** `EstimateTokens` assumes roughly three bytes per token. It is fast and conservative for code/Markdown, not model-accurate; the safety margin in `InputBudget` is what absorbs the error.
- **Chunking has a floor and an allowlist.** `SplitFileStructurally` clamps `maxTokens` up to `minChunkTokens`, so callers cannot request tiny chunks. Its top-level-declaration detection is a static language table (`topLevelDeclPrefixes`); an unlisted declaration keyword gets split at a non-boundary line.
- **Mermaid failures are silent.** A diagram with an unrecognized header, fewer than two non-blank lines, or unbalanced `subgraph`/brace depth is dropped without diagnostics. The `end` node-ID rewrite to `endNode` is context-sensitive, preserving legitimate `subgraph` terminators.
- **Containment and mutual exclusion are delegated.** `PruneDocs` resolves the docs directory through `security.SafeResolve` before mutating the filesystem, and `Run` holds an advisory lock for the duration. A crash between doc writes and pruning leaves stale files that the next run's `PruneDocs` removes — the wiki self-heals on the following invocation.

## Component Roles

- `runner.go`: the orchestrator — defines `RunOptions`, `RunResult`, `StageCacheStats`, the `ChatClient` seam, `SchemaVersion`, and `Run`, which sequences static analysis, budget-gated file briefs, topological module synthesis, global doc generation, cache-key composition, and atomic writes.
- `prompts.go`: the prompt factory — owns the `Default*Prompt` constants, `resolvePrompt`'s override-then-default fallback, and every prefix/build function whose byte-stability preserves KV-cache reuse across stages.
- `budget.go`: the capacity model — `EstimateTokens`, `InputBudget`, `ModuleFitsDirectly`, and `SplitFileStructurally`, deciding what fits in the context window and where an oversized input may legally be cut.
- `render.go`: the presentation contract — `RenderModuleDoc`, `RenderArchitectureDoc`, `RenderQuickstartDoc`, `RenderIndexDoc`, `ExtractModulePurpose`, `ExtractModuleCapsule`, and `SyncAgentsMD`'s marker-based splice, merging structured snapshot data with LLM prose.
- `finalize.go`: the last-mile cleaner — `FinalizeMarkdown` validates and sanitizes Mermaid blocks and rewrites internal links against `validDocs`, while `PruneDocs` reconciles the on-disk `docsDir` tree so only this run's documents survive.

## Public API

| Symbol | Kind | Signature | Source |
| --- | --- | --- | --- |
| `EstimateTokens` | func | `func EstimateTokens(s string) int` | `budget.go:43` |
| `InputBudget` | func | `func InputBudget(profile *ollama.ModelProfile, think *ollama.ThinkValue, systemPrompt, staticPrefix string) int` | `budget.go:52` |
| `ModuleFitsDirectly` | func | `func ModuleFitsDirectly(mod *analyze.Module, depSummaries []string, inputBudget int) bool` | `budget.go:66` |
| `SplitFileStructurally` | func | `func SplitFileStructurally(file analyze.FileInfo, maxTokens int) []string` | `budget.go:86` |
| `FinalizeMarkdown` | func | `func FinalizeMarkdown(content, docRelPath, docsDir string, validDocs map[string]struct{}, snapshot *analyze.RepoSnapshot) string` | `finalize.go:40` |
| `PruneDocs` | func | `func PruneDocs(repoRoot, docsDir string, validDocs map[string]struct{}) ([]string, error)` | `finalize.go:453` |
| `DefaultFileBriefPrompt` | const | `const DefaultFileBriefPrompt` | `prompts.go:13` |
| `DefaultModulePrompt` | const | `const DefaultModulePrompt` | `prompts.go:22` |
| `DefaultArchitecturePrompt` | const | `const DefaultArchitecturePrompt` | `prompts.go:34` |
| `DefaultQuickstartPrompt` | const | `const DefaultQuickstartPrompt` | `prompts.go:47` |
| `SystemPrompt` | func | `func SystemPrompt(language, extraInstructions string) string` | `prompts.go:62` |
| `FileBriefPrefix` | func | `func FileBriefPrefix(prompt, repoMap string) string` | `prompts.go:94` |
| `BuildFileBriefUserMessage` | func | `func BuildFileBriefUserMessage(prefix string, file analyze.FileInfo, chunkContent string, chunkIndex, chunkCount int) string` | `prompts.go:99` |
| `BuildFileConsolidationUserMessage` | func | `func BuildFileConsolidationUserMessage(prefix string, file analyze.FileInfo, chunkBriefs []string) string` | `prompts.go:121` |
| `ModulePrefix` | func | `func ModulePrefix(prompt, repoMap string) string` | `prompts.go:140` |
| `BuildModuleUserMessage` | func | `func BuildModuleUserMessage(prefix string, mod *analyze.Module, depSummaries []string, fileBriefs map[string]string, useRawSource bool) string` | `prompts.go:145` |
| `BuildGlobalProjectContext` | func | `func BuildGlobalProjectContext(snapshot *analyze.RepoSnapshot, moduleCapsules map[string]string) string` | `prompts.go:181` |
| `BuildGlobalUserMessage` | func | `func BuildGlobalUserMessage(globalCtx, taskPrompt string) string` | `prompts.go:204` |
| `RenderModuleDoc` | func | `func RenderModuleDoc(mod *analyze.Module, llmBody string) string` | `render.go:27` |
| `RenderArchitectureDoc` | func | `func RenderArchitectureDoc(snapshot *analyze.RepoSnapshot, llmBody string) string` | `render.go:66` |
| `RenderQuickstartDoc` | func | `func RenderQuickstartDoc(_ *analyze.RepoSnapshot, llmBody string) string` | `render.go:86` |
| `RenderIndexDoc` | func | `func RenderIndexDoc(snapshot *analyze.RepoSnapshot, modulePurposes map[string]string) string` | `render.go:98` |
| `ExtractModulePurpose` | func | `func ExtractModulePurpose(llmBody string) string` | `render.go:162` |
| `ExtractModuleCapsule` | func | `func ExtractModuleCapsule(mod *analyze.Module, llmBody string) string` | `render.go:220` |
| `SyncAgentsMD` | func | `func SyncAgentsMD(repoRoot, docsDir string) error` | `render.go:284` |
| `SchemaVersion` | const | `const SchemaVersion = "v2"` | `runner.go:19` |
| `ChatClient` | interface | `type ChatClient interface { Chat(ctx context.Context, req ollama.ChatRequest) (ollama.ChatResult, error); Stats() ollama.RunStats }` | `runner.go:22` |
| `RunOptions` | struct | `type RunOptions struct { RepoRoot string; Config config.Config; Force bool; Out io.Writer; Profile *ollama.ModelProfile; Client ChatClient }` | `runner.go:27` |
| `StageCacheStats` | struct | `type StageCacheStats struct { Hits int; Misses int }` | `runner.go:38` |
| `RunResult` | struct | `type RunResult struct { Snapshot *analyze.RepoSnapshot; Profile *ollama.ModelProfile; ExtractThink *ollama.ThinkValue; SynthThink *ollama.ThinkValue; FileCache StageCacheStats; ModuleCache StageCacheStats; ... (+4 more) }` | `runner.go:43` |
| `Run` | func | `func Run(ctx context.Context, opts RunOptions) (*RunResult, error)` | `runner.go:57` |
