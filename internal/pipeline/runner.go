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

const (
	SchemaVersion       = "v2"
	indexDocName        = "index.md"
	architectureDocName = "architecture.md"
	quickstartDocName   = "quickstart.md"
)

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

type runState struct {
	opts         RunOptions
	out          io.Writer
	snapshot     *analyze.RepoSnapshot
	extractThink *ollama.ThinkValue
	synthThink   *ollama.ThinkValue
	client       ChatClient
	store        *cache.Store
	res          *RunResult

	sysPrompt  string
	runtimeKey string

	filePromptHash       string
	modPromptHash        string
	archPrompt           string
	archPromptHash       string
	quickstartPrompt     string
	quickstartPromptHash string

	filePrefix string
	modPrefix  string
	fileBudget int

	needsBriefs    map[string]bool
	oversizedCount int
	fileBriefs     map[string]string

	moduleBodies   map[string]string
	modulePurposes map[string]string
	depCapsules    map[string]string
	moduleCapsules map[string]string
	moduleRendered map[string]string

	archBody string
	qsBody   string
}

type globalDocSpec struct {
	key        string
	kind       string
	target     string
	globalCtx  string
	taskPrompt string
}

// Run executes the unified, idempotent 5-stage documentation pipeline (Stage 0 -> Stage 4).
func Run(ctx context.Context, opts RunOptions) (*RunResult, error) {
	if err := validateRunOptions(opts); err != nil {
		return nil, err
	}

	lock, err := security.AcquireLock(opts.RepoRoot)
	if err != nil {
		return nil, err
	}
	defer lock.Unlock()

	if err := tools.EnsureGitignoreEntry(opts.RepoRoot, security.StateDirName+"/"); err != nil {
		return nil, fmt.Errorf("update .gitignore: %w", err)
	}

	st, err := newRunState(ctx, opts)
	if err != nil {
		return nil, err
	}
	if err := st.runStage1(ctx); err != nil {
		return nil, err
	}
	if err := st.runStage2(ctx); err != nil {
		return nil, err
	}
	if err := st.runStage3(ctx); err != nil {
		return nil, err
	}
	if err := st.runStage4(); err != nil {
		return nil, err
	}

	st.res.OllamaStats = st.client.Stats()
	return st.res, nil
}

func validateRunOptions(opts RunOptions) error {
	if strings.TrimSpace(opts.RepoRoot) == "" {
		return fmt.Errorf("repository root is required")
	}
	if strings.TrimSpace(opts.Config.DocsDir) == "" {
		return fmt.Errorf("docs_dir is required")
	}
	if opts.Profile == nil && strings.TrimSpace(opts.Config.Model) == "" {
		return fmt.Errorf("model is required; run 'code-reducer setup' or pass --model")
	}
	return nil
}

func newRunState(ctx context.Context, opts RunOptions) (*runState, error) {
	out := opts.Out
	if out == nil {
		out = io.Discard
	}

	snapshot, err := runStage0(opts, out)
	if err != nil {
		return nil, err
	}

	profile, extractThink, synthThink, err := resolveModelAndThink(ctx, opts, out)
	if err != nil {
		return nil, err
	}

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

	filePrefix := FileBriefPrefix(filePrompt, snapshot.RepoMap)
	modPrefix := ModulePrefix(modPrompt, snapshot.RepoMap)
	fileBudget := InputBudget(profile, extractThink, sysPrompt, filePrefix)
	modBudget := InputBudget(profile, synthThink, sysPrompt, modPrefix)
	needsBriefs, oversizedCount := selectOversizedModules(snapshot.Modules, modBudget)

	modCount := len(snapshot.Modules)
	return &runState{
		opts:                 opts,
		out:                  out,
		snapshot:             snapshot,
		extractThink:         extractThink,
		synthThink:           synthThink,
		client:               client,
		store:                store,
		sysPrompt:            sysPrompt,
		runtimeKey:           runtimeKey,
		filePromptHash:       cache.HashStrings(filePrompt),
		modPromptHash:        cache.HashStrings(modPrompt),
		archPrompt:           archPrompt,
		archPromptHash:       cache.HashStrings(archPrompt),
		quickstartPrompt:     quickstartPrompt,
		quickstartPromptHash: cache.HashStrings(quickstartPrompt),
		filePrefix:           filePrefix,
		modPrefix:            modPrefix,
		fileBudget:           fileBudget,
		needsBriefs:          needsBriefs,
		oversizedCount:       oversizedCount,
		fileBriefs:           make(map[string]string),
		moduleBodies:         make(map[string]string, modCount),
		modulePurposes:       make(map[string]string, modCount),
		depCapsules:          make(map[string]string, modCount),
		moduleCapsules:       make(map[string]string, modCount),
		moduleRendered:       make(map[string]string, modCount),
		res: &RunResult{
			Snapshot:     snapshot,
			Profile:      profile,
			ExtractThink: extractThink,
			SynthThink:   synthThink,
		},
	}, nil
}

func runStage0(opts RunOptions, out io.Writer) (*analyze.RepoSnapshot, error) {
	snapshot, err := analyze.Analyze(opts.RepoRoot, opts.Config.DocsDir, opts.Config.Ignore)
	if err != nil {
		return nil, fmt.Errorf("static analysis failed: %w", err)
	}
	if len(snapshot.Modules) == 0 {
		return nil, fmt.Errorf("no source modules found in %s", opts.RepoRoot)
	}
	fmt.Fprintf(out, "Stage 0: analyzed %d modules (%d manifests)\n", len(snapshot.Modules), len(snapshot.Manifests))
	return snapshot, nil
}

func resolveModelAndThink(ctx context.Context, opts RunOptions, out io.Writer) (*ollama.ModelProfile, *ollama.ThinkValue, *ollama.ThinkValue, error) {
	profile := opts.Profile
	if profile == nil {
		var err error
		profile, err = ollama.Inspect(ctx, opts.Config.OllamaURL, opts.Config.Model, opts.Config.NumCtx, opts.Config.Sampling)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("inspect model %q: %w", opts.Config.Model, err)
		}
	}

	warnings := append([]string(nil), profile.Warnings...)
	extractThink, warn := profile.ResolveThink(opts.Config.ExtractReasoningEffort)
	if warn != "" {
		warnings = append(warnings, warn)
	}
	synthThink, warn := profile.ResolveThink(opts.Config.ReasoningEffort)
	if warn != "" {
		warnings = append(warnings, warn)
	}
	for _, w := range warnings {
		fmt.Fprintf(out, "Warning: %s\n", w)
	}
	fmt.Fprintf(out, "Model: %s | think=extract:%s,synth:%s\n", profile.Summary(), extractThink.String(), synthThink.String())
	return profile, extractThink, synthThink, nil
}

func selectOversizedModules(modules []*analyze.Module, modBudget int) (map[string]bool, int) {
	needsBriefs := make(map[string]bool, len(modules))
	oversizedCount := 0
	for _, mod := range modules {
		if !moduleFitsDirectlyWithDepReserve(mod, modBudget) {
			needsBriefs[mod.Path] = true
			oversizedCount++
		}
	}
	return needsBriefs, oversizedCount
}

func (s *runState) lookupCache(key string) (string, bool, error) {
	if s.opts.Force {
		return "", false, nil
	}
	entry, hit, err := s.store.Get(key)
	if err != nil || !hit {
		return "", false, err
	}
	return entry.Content, true, nil
}

// runStage1 extracts consecutive file briefs ONLY for oversized modules (single extractThink setting).
func (s *runState) runStage1(ctx context.Context) error {
	if s.oversizedCount == 0 {
		return nil
	}
	fmt.Fprintf(s.out, "Stage 1: extracting file briefs for %d oversized module(s)\n", s.oversizedCount)
	for _, mod := range s.snapshot.Modules {
		if !s.needsBriefs[mod.Path] {
			continue
		}
		for _, file := range mod.Files {
			if err := s.extractFileBrief(ctx, file); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *runState) extractFileBrief(ctx context.Context, file analyze.FileInfo) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	key := cache.FileBriefKey(s.runtimeKey, s.extractThink.String(), s.filePromptHash, file.BaseName, file.ContentHash, file.OutlineHash)
	content, hit, err := s.lookupCache(key)
	if err != nil {
		return err
	}
	if hit {
		s.res.FileCache.Hits++
		s.fileBriefs[file.RelPath] = content
		return nil
	}

	s.res.FileCache.Misses++
	fmt.Fprintf(s.out, "  [file] %s\n", file.RelPath)
	brief, err := s.generateFileBrief(ctx, file)
	if err != nil {
		return fmt.Errorf("file brief for %s: %w", file.RelPath, err)
	}
	if err := s.store.Put(cache.Entry{
		Key:     key,
		Kind:    "file",
		Target:  file.RelPath,
		Content: brief,
	}); err != nil {
		return err
	}
	s.fileBriefs[file.RelPath] = brief
	return nil
}

func (s *runState) generateFileBrief(ctx context.Context, file analyze.FileInfo) (string, error) {
	chunks := SplitFileStructurally(file, s.fileBudget)
	if len(chunks) == 1 {
		res, err := s.client.Chat(ctx, ollama.ChatRequest{
			System: s.sysPrompt,
			User:   BuildFileBriefUserMessage(s.filePrefix, file, chunks[0], 1, 1),
			Think:  s.extractThink,
		})
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(res.Content), nil
	}

	chunkBriefs := make([]string, len(chunks))
	for i, chunk := range chunks {
		res, err := s.client.Chat(ctx, ollama.ChatRequest{
			System: s.sysPrompt,
			User:   BuildFileBriefUserMessage(s.filePrefix, file, chunk, i+1, len(chunks)),
			Think:  s.extractThink,
		})
		if err != nil {
			return "", err
		}
		chunkBriefs[i] = strings.TrimSpace(res.Content)
	}

	consolidated, err := s.client.Chat(ctx, ollama.ChatRequest{
		System: s.sysPrompt,
		User:   BuildFileConsolidationUserMessage(s.filePrefix, file, chunkBriefs),
		Think:  s.extractThink,
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(consolidated.Content), nil
}

// runStage2 synthesizes module docs consecutively in topological order (single synthThink setting).
func (s *runState) runStage2(ctx context.Context) error {
	fmt.Fprintf(s.out, "Stage 2: synthesizing %d module(s)\n", len(s.snapshot.Modules))
	for _, mod := range s.snapshot.Modules {
		if err := s.synthesizeModule(ctx, mod); err != nil {
			return err
		}
	}
	return nil
}

func (s *runState) synthesizeModule(ctx context.Context, mod *analyze.Module) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	useRaw := !s.needsBriefs[mod.Path]
	inputHashes := s.moduleInputHashes(mod, useRaw)
	key := cache.ModuleKey(s.runtimeKey, s.synthThink.String(), s.modPromptHash, mod.Path, mod.StaticFactsHash, mod.DependsOn, inputHashes)

	body, hit, err := s.lookupCache(key)
	if err != nil {
		return err
	}
	if hit {
		s.res.ModuleCache.Hits++
	} else {
		body, err = s.generateModuleBody(ctx, mod, key, useRaw)
		if err != nil {
			return err
		}
	}

	s.moduleBodies[mod.Path] = body
	s.modulePurposes[mod.Path] = ExtractModulePurpose(body)
	s.depCapsules[mod.Path] = extractDepCapsule(mod, body)
	s.moduleCapsules[mod.Path] = ExtractModuleCapsule(mod, body)
	s.moduleRendered[mod.Path] = RenderModuleDoc(mod, body)
	return nil
}

func (s *runState) moduleInputHashes(mod *analyze.Module, useRaw bool) []string {
	inputHashes := make([]string, len(mod.Files))
	for i, f := range mod.Files {
		if useRaw {
			inputHashes[i] = "src:" + f.BaseName + ":" + f.ContentHash
		} else {
			inputHashes[i] = "brief:" + f.BaseName + ":" + cache.HashStrings(s.fileBriefs[f.RelPath])
		}
	}
	return inputHashes
}

func (s *runState) generateModuleBody(ctx context.Context, mod *analyze.Module, key string, useRaw bool) (string, error) {
	s.res.ModuleCache.Misses++
	fmt.Fprintf(s.out, "  [module] %s\n", mod.Path)
	depSummaries := make([]string, 0, len(mod.DependsOn))
	for _, dep := range mod.DependsOn {
		if capText := s.depCapsules[dep]; capText != "" {
			depSummaries = append(depSummaries, fmt.Sprintf("#### Dependency: %s\n%s", dep, capText))
		}
	}

	userMsg := BuildModuleUserMessage(s.modPrefix, mod, depSummaries, s.fileBriefs, useRaw)
	chatRes, err := s.client.Chat(ctx, ollama.ChatRequest{
		System: s.sysPrompt,
		User:   userMsg,
		Think:  s.synthThink,
	})
	if err != nil {
		return "", fmt.Errorf("synthesize module %s: %w", mod.Path, err)
	}
	body := strings.TrimSpace(chatRes.Content)
	if err := s.store.Put(cache.Entry{
		Key:     key,
		Kind:    "module",
		Target:  mod.Path,
		Content: body,
	}); err != nil {
		return "", err
	}
	return body, nil
}

// runStage3 generates global docs sharing a byte-identical GlobalProjectContext prefix.
func (s *runState) runStage3(ctx context.Context) error {
	fmt.Fprintf(s.out, "Stage 3: generating %s and %s\n", architectureDocName, quickstartDocName)
	globalCtx := BuildGlobalProjectContext(s.snapshot, s.moduleCapsules)

	moduleDocHashes := make([]string, len(s.snapshot.Modules))
	moduleCapsuleHashes := make([]string, len(s.snapshot.Modules))
	for i, mod := range s.snapshot.Modules {
		moduleDocHashes[i] = cache.HashStrings(mod.Path, s.moduleBodies[mod.Path])
		moduleCapsuleHashes[i] = cache.HashStrings(mod.Path, s.moduleCapsules[mod.Path])
	}

	archKey := cache.ArchKey(s.runtimeKey, s.synthThink.String(), s.archPromptHash, s.snapshot.RepoMapHash, moduleDocHashes)
	archBody, err := s.runGlobalDoc(ctx, globalDocSpec{
		key:        archKey,
		kind:       "architecture",
		target:     architectureDocName,
		globalCtx:  globalCtx,
		taskPrompt: s.archPrompt,
	})
	if err != nil {
		return err
	}
	s.archBody = archBody

	qsKey := cache.QuickstartKey(s.runtimeKey, s.synthThink.String(), s.quickstartPromptHash, s.snapshot.RepoMapHash, s.snapshot.ManifestsHash, moduleCapsuleHashes)
	qsBody, err := s.runGlobalDoc(ctx, globalDocSpec{
		key:        qsKey,
		kind:       "quickstart",
		target:     quickstartDocName,
		globalCtx:  globalCtx,
		taskPrompt: s.quickstartPrompt,
	})
	if err != nil {
		return err
	}
	s.qsBody = qsBody
	return nil
}

func (s *runState) runGlobalDoc(ctx context.Context, spec globalDocSpec) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	content, hit, err := s.lookupCache(spec.key)
	if err != nil {
		return "", err
	}
	if hit {
		s.res.GlobalCache.Hits++
		return content, nil
	}

	fmt.Fprintf(s.out, "  [global] %s\n", spec.target)
	chatRes, err := s.client.Chat(ctx, ollama.ChatRequest{
		System: s.sysPrompt,
		User:   BuildGlobalUserMessage(spec.globalCtx, spec.taskPrompt),
		Think:  s.synthThink,
	})
	if err != nil {
		return "", fmt.Errorf("generate %s: %w", spec.target, err)
	}
	content = strings.TrimSpace(chatRes.Content)
	if err := s.store.Put(cache.Entry{
		Key:     spec.key,
		Kind:    spec.kind,
		Target:  spec.target,
		Content: content,
	}); err != nil {
		return "", err
	}
	s.res.GlobalCache.Misses++
	return content, nil
}

// runStage4 finalizes, writes docs atomically, prunes stale files, and syncs AGENTS.md.
func (s *runState) runStage4() error {
	fmt.Fprintf(s.out, "Stage 4: finalizing and writing documentation to %s/\n", s.opts.Config.DocsDir)
	validDocs := make(map[string]struct{}, len(s.snapshot.Modules)+3)
	validDocs[indexDocName] = struct{}{}
	validDocs[architectureDocName] = struct{}{}
	validDocs[quickstartDocName] = struct{}{}
	for _, mod := range s.snapshot.Modules {
		validDocs[mod.DocPath] = struct{}{}
	}

	docsToWrite := make(map[string]string, len(validDocs))
	for _, mod := range s.snapshot.Modules {
		docsToWrite[mod.DocPath] = FinalizeMarkdown(s.moduleRendered[mod.Path], mod.DocPath, s.opts.Config.DocsDir, validDocs, s.snapshot)
	}
	docsToWrite[architectureDocName] = FinalizeMarkdown(RenderArchitectureDoc(s.snapshot, s.archBody), architectureDocName, s.opts.Config.DocsDir, validDocs, s.snapshot)
	docsToWrite[quickstartDocName] = FinalizeMarkdown(RenderQuickstartDoc(s.snapshot, s.qsBody), quickstartDocName, s.opts.Config.DocsDir, validDocs, s.snapshot)
	docsToWrite[indexDocName] = RenderIndexDoc(s.snapshot, s.modulePurposes)

	written := make([]string, 0, len(docsToWrite))
	for docRel := range docsToWrite {
		written = append(written, docRel)
	}
	sort.Strings(written)

	for _, docRel := range written {
		targetRel := filepath.Join(s.opts.Config.DocsDir, filepath.FromSlash(docRel))
		if err := tools.WriteFileSafely(s.opts.RepoRoot, targetRel, []byte(docsToWrite[docRel])); err != nil {
			return fmt.Errorf("write %s: %w", docRel, err)
		}
	}

	pruned, err := PruneDocs(s.opts.RepoRoot, s.opts.Config.DocsDir, validDocs)
	if err != nil {
		return fmt.Errorf("prune orphaned docs: %w", err)
	}
	if err := SyncAgentsMD(s.opts.RepoRoot, s.opts.Config.DocsDir); err != nil {
		return fmt.Errorf("sync AGENTS.md: %w", err)
	}

	s.res.WrittenDocs = written
	s.res.PrunedDocs = pruned
	return nil
}
