package pipeline

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"

	"github.com/arrase/code-reducer/internal/analyze"
	"github.com/arrase/code-reducer/internal/cache"
	"github.com/arrase/code-reducer/internal/config"
	"github.com/arrase/code-reducer/internal/ollama"
	"github.com/arrase/code-reducer/internal/security"
	"github.com/arrase/code-reducer/internal/tools"
)

const SchemaVersion = "v2"

// ChatClient is the minimal Ollama chat interface required by the pipeline runner.
type ChatClient interface {
	Chat(ctx context.Context, req ollama.ChatRequest) (ollama.ChatResult, error)
	Stats() ollama.RunStats
}

type RunOptions struct {
	RepoRoot string
	Config   config.Config
	Force    bool
	Out      io.Writer

	// Optional overrides for deterministic testing; nil in production uses Ollama directly.
	Profile *ollama.ModelProfile
	Client  ChatClient
}

type StageCacheStats struct {
	Hits   int
	Misses int
}

type RunResult struct {
	Snapshot     *analyze.RepoSnapshot
	Profile      *ollama.ModelProfile
	ExtractThink *ollama.ThinkValue
	SynthThink   *ollama.ThinkValue
	FileCache    StageCacheStats
	ModuleCache  StageCacheStats
	GlobalCache  StageCacheStats
	WrittenDocs  []string
	PrunedDocs   []string
	OllamaStats  ollama.RunStats
}

// Run executes the unified, idempotent 5-stage documentation pipeline (Stage 0 -> Stage 4).
func Run(ctx context.Context, opts RunOptions) (*RunResult, error) {
	if strings.TrimSpace(opts.RepoRoot) == "" {
		return nil, fmt.Errorf("repository root is required")
	}
	if strings.TrimSpace(opts.Config.DocsDir) == "" {
		return nil, fmt.Errorf("docs_dir is required")
	}
	if opts.Profile == nil && strings.TrimSpace(opts.Config.Model) == "" {
		return nil, fmt.Errorf("model is required; run 'code-reducer setup' or pass --model")
	}

	out := opts.Out
	if out == nil {
		out = io.Discard
	}

	lock, err := security.AcquireLock(opts.RepoRoot)
	if err != nil {
		return nil, err
	}
	defer lock.Unlock()

	if err := tools.EnsureGitignoreEntry(opts.RepoRoot, security.StateDirName+"/"); err != nil {
		return nil, fmt.Errorf("update .gitignore: %w", err)
	}

	// Stage 0: Deterministic offline static analysis.
	snapshot, err := analyze.Analyze(opts.RepoRoot, opts.Config.DocsDir, opts.Config.Ignore)
	if err != nil {
		return nil, fmt.Errorf("static analysis failed: %w", err)
	}
	if len(snapshot.Modules) == 0 {
		return nil, fmt.Errorf("no source modules found in %s", opts.RepoRoot)
	}
	fmt.Fprintf(out, "Stage 0: analyzed %d modules (%d manifests)\n", len(snapshot.Modules), len(snapshot.Manifests))

	// Inspect model profile & resolve thinking modes.
	profile := opts.Profile
	if profile == nil {
		profile, err = ollama.Inspect(ctx, opts.Config.OllamaURL, opts.Config.Model, opts.Config.NumCtx, opts.Config.Sampling)
		if err != nil {
			return nil, fmt.Errorf("inspect model %q: %w", opts.Config.Model, err)
		}
	}
	for _, w := range profile.Warnings {
		fmt.Fprintf(out, "Warning: %s\n", w)
	}

	extractThink, warn := profile.ResolveThink(opts.Config.ExtractReasoningEffort)
	if warn != "" {
		fmt.Fprintf(out, "Warning: %s\n", warn)
	}
	synthThink, warn := profile.ResolveThink(opts.Config.ReasoningEffort)
	if warn != "" {
		fmt.Fprintf(out, "Warning: %s\n", warn)
	}
	fmt.Fprintf(out, "Model: %s | think=extract:%s,synth:%s\n", profile.Summary(), extractThink.String(), synthThink.String())

	client := opts.Client
	if client == nil {
		client = ollama.NewClient(opts.Config.OllamaURL, profile, opts.Config.KeepAlive)
	}

	store, err := cache.Open(opts.RepoRoot)
	if err != nil {
		return nil, fmt.Errorf("open cache: %w", err)
	}

	sysPrompt := SystemPrompt(opts.Config.Language, opts.Config.ExtraInstructions)
	runtimeKey := cache.RuntimeKey(
		SchemaVersion,
		profile.Name,
		profile.Sampling.CanonicalString(),
		opts.Config.Language,
		profile.NumCtx,
		sysPrompt,
	)

	filePrompt := resolvePrompt(opts.Config.Prompts.FileBrief, DefaultFileBriefPrompt)
	modPrompt := resolvePrompt(opts.Config.Prompts.Module, DefaultModulePrompt)
	archPrompt := resolvePrompt(opts.Config.Prompts.Architecture, DefaultArchitecturePrompt)
	quickstartPrompt := resolvePrompt(opts.Config.Prompts.Quickstart, DefaultQuickstartPrompt)

	filePromptHash := cache.HashStrings(filePrompt)
	modPromptHash := cache.HashStrings(modPrompt)
	archPromptHash := cache.HashStrings(archPrompt)
	quickstartPromptHash := cache.HashStrings(quickstartPrompt)

	filePrefix := FileBriefPrefix(filePrompt, snapshot.RepoMap)
	modPrefix := ModulePrefix(modPrompt, snapshot.RepoMap)

	fileBudget := InputBudget(profile, extractThink, sysPrompt, filePrefix)
	modBudget := InputBudget(profile, synthThink, sysPrompt, modPrefix)

	res := &RunResult{
		Snapshot:     snapshot,
		Profile:      profile,
		ExtractThink: extractThink,
		SynthThink:   synthThink,
	}

	// Determine which modules require Stage 1 file brief compression.
	needsBriefs := make(map[string]bool, len(snapshot.Modules))
	oversizedCount := 0
	for _, mod := range snapshot.Modules {
		if !moduleFitsDirectlyWithDepReserve(mod, modBudget) {
			needsBriefs[mod.Path] = true
			oversizedCount++
		}
	}

	// Stage 1: Consecutive file briefs ONLY for oversized modules (single extractThink setting).
	fileBriefs := make(map[string]string)
	if oversizedCount > 0 {
		fmt.Fprintf(out, "Stage 1: extracting file briefs for %d oversized module(s)\n", oversizedCount)
		for _, mod := range snapshot.Modules {
			if !needsBriefs[mod.Path] {
				continue
			}
			for _, file := range mod.Files {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				key := cache.FileBriefKey(runtimeKey, extractThink.String(), filePromptHash, file.BaseName, file.ContentHash, file.OutlineHash)
				if !opts.Force {
					entry, hit, err := store.Get(key)
					if err != nil {
						return nil, err
					}
					if hit {
						res.FileCache.Hits++
						fileBriefs[file.RelPath] = entry.Content
						continue
					}
				}

				res.FileCache.Misses++
				fmt.Fprintf(out, "  [file] %s\n", file.RelPath)
				brief, err := generateFileBrief(ctx, client, sysPrompt, filePrefix, extractThink, file, fileBudget)
				if err != nil {
					return nil, fmt.Errorf("file brief for %s: %w", file.RelPath, err)
				}
				if err := store.Put(cache.Entry{
					Key:     key,
					Kind:    "file",
					Target:  file.RelPath,
					Content: brief,
				}); err != nil {
					return nil, err
				}
				fileBriefs[file.RelPath] = brief
			}
		}
	}

	// Stage 2: Consecutive module docs in topological order (single synthThink setting).
	fmt.Fprintf(out, "Stage 2: synthesizing %d module(s)\n", len(snapshot.Modules))
	moduleBodies := make(map[string]string, len(snapshot.Modules))
	modulePurposes := make(map[string]string, len(snapshot.Modules))
	depCapsules := make(map[string]string, len(snapshot.Modules))
	moduleCapsules := make(map[string]string, len(snapshot.Modules))
	moduleRendered := make(map[string]string, len(snapshot.Modules))

	for _, mod := range snapshot.Modules {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		useRaw := !needsBriefs[mod.Path]
		inputHashes := make([]string, len(mod.Files))
		for i, f := range mod.Files {
			if useRaw {
				inputHashes[i] = "src:" + f.BaseName + ":" + f.ContentHash
			} else {
				inputHashes[i] = "brief:" + f.BaseName + ":" + cache.HashStrings(fileBriefs[f.RelPath])
			}
		}

		key := cache.ModuleKey(runtimeKey, synthThink.String(), modPromptHash, mod.Path, mod.StaticFactsHash, mod.DependsOn, inputHashes)
		var body string
		var hit bool
		if !opts.Force {
			entry, found, err := store.Get(key)
			if err != nil {
				return nil, err
			}
			if found {
				hit = true
				body = entry.Content
				res.ModuleCache.Hits++
			}
		}

		if !hit {
			res.ModuleCache.Misses++
			fmt.Fprintf(out, "  [module] %s\n", mod.Path)
			depSummaries := make([]string, 0, len(mod.DependsOn))
			for _, dep := range mod.DependsOn {
				if capText := depCapsules[dep]; capText != "" {
					depSummaries = append(depSummaries, fmt.Sprintf("#### Dependency: %s\n%s", dep, capText))
				}
			}

			userMsg := BuildModuleUserMessage(modPrefix, mod, depSummaries, fileBriefs, useRaw)
			chatRes, err := client.Chat(ctx, ollama.ChatRequest{
				System: sysPrompt,
				User:   userMsg,
				Think:  synthThink,
			})
			if err != nil {
				return nil, fmt.Errorf("synthesize module %s: %w", mod.Path, err)
			}
			body = strings.TrimSpace(chatRes.Content)
			if err := store.Put(cache.Entry{
				Key:     key,
				Kind:    "module",
				Target:  mod.Path,
				Content: body,
			}); err != nil {
				return nil, err
			}
		}

		moduleBodies[mod.Path] = body
		modulePurposes[mod.Path] = ExtractModulePurpose(body)
		depCapsules[mod.Path] = extractDepCapsule(mod, body)
		moduleCapsules[mod.Path] = ExtractModuleCapsule(mod, body)
		moduleRendered[mod.Path] = RenderModuleDoc(mod, body)
	}

	// Stage 3: Global docs sharing byte-identical GlobalProjectContext prefix (architecture.md -> quickstart.md).
	fmt.Fprintf(out, "Stage 3: generating architecture.md and quickstart.md\n")
	globalCtx := BuildGlobalProjectContext(snapshot, moduleCapsules)

	moduleDocHashes := make([]string, len(snapshot.Modules))
	moduleCapsuleHashes := make([]string, len(snapshot.Modules))
	for i, mod := range snapshot.Modules {
		moduleDocHashes[i] = cache.HashStrings(mod.Path, moduleBodies[mod.Path])
		moduleCapsuleHashes[i] = cache.HashStrings(mod.Path, moduleCapsules[mod.Path])
	}

	archKey := cache.ArchKey(runtimeKey, synthThink.String(), archPromptHash, snapshot.RepoMapHash, moduleDocHashes)
	archBody, archHit, err := runGlobalDoc(ctx, client, store, opts.Force, archKey, "architecture", "architecture.md", sysPrompt, globalCtx, archPrompt, synthThink, out)
	if err != nil {
		return nil, err
	}
	if archHit {
		res.GlobalCache.Hits++
	} else {
		res.GlobalCache.Misses++
	}

	qsKey := cache.QuickstartKey(runtimeKey, synthThink.String(), quickstartPromptHash, snapshot.RepoMapHash, snapshot.ManifestsHash, moduleCapsuleHashes)
	qsBody, qsHit, err := runGlobalDoc(ctx, client, store, opts.Force, qsKey, "quickstart", "quickstart.md", sysPrompt, globalCtx, quickstartPrompt, synthThink, out)
	if err != nil {
		return nil, err
	}
	if qsHit {
		res.GlobalCache.Hits++
	} else {
		res.GlobalCache.Misses++
	}

	// Stage 4: Finalize, write docs atomically, prune stale files, sync AGENTS.md.
	fmt.Fprintf(out, "Stage 4: finalizing and writing documentation to %s/\n", opts.Config.DocsDir)
	validDocs := make(map[string]struct{}, len(snapshot.Modules)+3)
	validDocs["index.md"] = struct{}{}
	validDocs["architecture.md"] = struct{}{}
	validDocs["quickstart.md"] = struct{}{}
	for _, mod := range snapshot.Modules {
		validDocs[mod.DocPath] = struct{}{}
	}

	docsToWrite := make(map[string]string, len(validDocs))
	for _, mod := range snapshot.Modules {
		docsToWrite[mod.DocPath] = FinalizeMarkdown(moduleRendered[mod.Path], mod.DocPath, opts.Config.DocsDir, validDocs, snapshot)
	}
	docsToWrite["architecture.md"] = FinalizeMarkdown(RenderArchitectureDoc(snapshot, archBody), "architecture.md", opts.Config.DocsDir, validDocs, snapshot)
	docsToWrite["quickstart.md"] = FinalizeMarkdown(RenderQuickstartDoc(snapshot, qsBody), "quickstart.md", opts.Config.DocsDir, validDocs, snapshot)
	docsToWrite["index.md"] = RenderIndexDoc(snapshot, modulePurposes)

	written := make([]string, 0, len(docsToWrite))
	for docRel := range docsToWrite {
		written = append(written, docRel)
	}
	sort.Strings(written)

	for _, docRel := range written {
		targetRel := filepath.Join(opts.Config.DocsDir, filepath.FromSlash(docRel))
		if err := tools.WriteFileSafely(opts.RepoRoot, targetRel, []byte(docsToWrite[docRel])); err != nil {
			return nil, fmt.Errorf("write %s: %w", docRel, err)
		}
	}

	pruned, err := PruneDocs(opts.RepoRoot, opts.Config.DocsDir, validDocs)
	if err != nil {
		return nil, fmt.Errorf("prune orphaned docs: %w", err)
	}

	if err := SyncAgentsMD(opts.RepoRoot, opts.Config.DocsDir); err != nil {
		return nil, fmt.Errorf("sync AGENTS.md: %w", err)
	}

	res.WrittenDocs = written
	res.PrunedDocs = pruned
	res.OllamaStats = client.Stats()
	return res, nil
}

func generateFileBrief(
	ctx context.Context,
	client ChatClient,
	sysPrompt, filePrefix string,
	extractThink *ollama.ThinkValue,
	file analyze.FileInfo,
	fileBudget int,
) (string, error) {
	chunks := SplitFileStructurally(file, fileBudget)
	if len(chunks) == 1 {
		res, err := client.Chat(ctx, ollama.ChatRequest{
			System: sysPrompt,
			User:   BuildFileBriefUserMessage(filePrefix, file, chunks[0], 1, 1),
			Think:  extractThink,
		})
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(res.Content), nil
	}

	chunkBriefs := make([]string, len(chunks))
	for i, chunk := range chunks {
		res, err := client.Chat(ctx, ollama.ChatRequest{
			System: sysPrompt,
			User:   BuildFileBriefUserMessage(filePrefix, file, chunk, i+1, len(chunks)),
			Think:  extractThink,
		})
		if err != nil {
			return "", err
		}
		chunkBriefs[i] = strings.TrimSpace(res.Content)
	}

	consolidated, err := client.Chat(ctx, ollama.ChatRequest{
		System: sysPrompt,
		User:   BuildFileConsolidationUserMessage(filePrefix, file, chunkBriefs),
		Think:  extractThink,
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(consolidated.Content), nil
}

func runGlobalDoc(
	ctx context.Context,
	client ChatClient,
	store *cache.Store,
	force bool,
	key, kind, target string,
	sysPrompt, globalCtx, taskPrompt string,
	synthThink *ollama.ThinkValue,
	out io.Writer,
) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	if !force {
		entry, hit, err := store.Get(key)
		if err != nil {
			return "", false, err
		}
		if hit {
			return entry.Content, true, nil
		}
	}

	fmt.Fprintf(out, "  [global] %s\n", target)
	chatRes, err := client.Chat(ctx, ollama.ChatRequest{
		System: sysPrompt,
		User:   BuildGlobalUserMessage(globalCtx, taskPrompt),
		Think:  synthThink,
	})
	if err != nil {
		return "", false, fmt.Errorf("generate %s: %w", target, err)
	}
	content := strings.TrimSpace(chatRes.Content)
	if err := store.Put(cache.Entry{
		Key:     key,
		Kind:    kind,
		Target:  target,
		Content: content,
	}); err != nil {
		return "", false, err
	}
	return content, false, nil
}
