# Content-Addressed Merkle Cache & KV-Cache Optimization

Code-Reducer optimizes both **disk caching** (avoiding redundant LLM calls across edits and branch switches) and **Ollama KV/SSM prefix caching** (accelerating prompt evaluation across consecutive calls within a run).

---

## Content-Addressed Disk Cache (`internal/cache`)

Every LLM artifact is stored as an immutable JSON record under `<repoRoot>/.code-reducer/cache/<sha256>.json` (`0600` permissions), written atomically via temp file + rename immediately upon completion.

- **Zero Lost Work on Interrupt**: Pressing `Ctrl+C` mid-run preserves every already-completed file brief, module doc, and global doc. Re-running `code-reducer generate` resumes seamlessly from disk.
- **Clean Wiki Output**: `<docs_dir>/` contains pure Markdown only; runtime state and cache live inside `<repoRoot>/.code-reducer/` (auto-added to `.gitignore`).
- **Branch-Switch Reuse**: Normal `generate` runs never prune unused cache blobs. Switching Git branches or reverting an edit yields 100% cache hits (`0` LLM calls). Use `code-reducer cache stats` and `code-reducer cache clean` to inspect or reclaim disk space.

---

## Stage-Scoped Merkle Keys

All keys are built via length-prefixed SHA-256 (`cache.HashStrings`) with domain separation tags and sorted set inputs (`hashSorted`), preventing concatenation collisions and ordering jitter:

| Key Builder | Inputs Hashed | Invalidation Scope |
| :--- | :--- | :--- |
| `RuntimeKey` | `pipeline.SchemaVersion`, `modelID`, canonical resolved `sampling`, `language`, `numCtx`, `systemPrompt` | Rotates all stages when model, context size, sampling, language, or system prompt changes. |
| `FileBriefKey` | `"file"`, `RuntimeKey`, `extractThink`, `filePromptHash`, `baseName`, `contentHash`, `outlineHash` | Independent of module/global prompts and sibling files; reuses cache across file moves/renames. |
| `ModuleKey` | `"module"`, `RuntimeKey`, `synthThink`, `modulePromptHash`, `modulePath`, `staticFactsHash`, sorted `DependsOn`, sorted source/brief input hashes | Intentionally excludes global `RepoMap`; editing unrelated module B never invalidates cached module A. |
| `ArchKey` | `"arch"`, `RuntimeKey`, `synthThink`, `archPromptHash`, `repoMapHash`, sorted `(modulePath, moduleBody)` hashes | Rebuilds `architecture.md` only when repo structure, module docs, or `architecture` prompt changes. |
| `QuickstartKey` | `"quickstart"`, `RuntimeKey`, `synthThink`, `quickstartPromptHash`, `repoMapHash`, `manifestsHash`, sorted `(modulePath, moduleCapsule)` hashes | Editing `prompts.quickstart` or manifests rebuilds `quickstart.md` without touching modules or `architecture.md`. |

---

## Ollama KV/SSM Prefix Cache Design

Modern local models (including hybrid SSM/recurrent + attention MoE models like `qwen4:35b-a3b`) rely on exact prefix stability to reuse prompt cache checkpoints:

1. **One Byte-Identical `SystemPrompt`**: Every Stage 1, Stage 2, and Stage 3 call uses the exact same `system` message — phase-specific instructions are never placed in `system`.
2. **Prefix-First User Messages**:
   - Stage 1: `[FileBriefPrompt + RepoMap] + "\n---\n" + [TargetFile]`
   - Stage 2: `[ModulePrompt + RepoMap] + "\n---\n" + [StaticFacts + DepCapsules + Source/Briefs]`
   - Stage 3: `[GlobalProjectContext (RepoMap + Manifests + ModuleCapsules)] + "\n---\n" + [ArchitecturePrompt | QuickstartPrompt]`
   Because `quickstart.md` runs immediately after `architecture.md` with the exact same `system`, `think`, and leading `GlobalProjectContext`, prompt evaluation achieves near-total prefix reuse.
3. **Phase-Batched Sequential Execution (`concurrency = 1`)**: Runs all Stage 1 calls consecutively (`extract_reasoning_effort`), then Stage 2 and Stage 3 consecutively (`reasoning_effort`) — at most **1** thinking-mode transition per run, with fixed `num_ctx` and `keep_alive: 10m` so Ollama experiences **0 model reloads**.
4. **End-of-Run Telemetry**: `RunStats.Summary()` reports call count, prompt tokens and prompt tok/s (directly surfacing KV-cache speedups), generated tokens and tok/s, total load duration, and reload count.
