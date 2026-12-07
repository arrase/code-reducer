package pipeline

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arrase/code-reducer/internal/analyze"
	"github.com/arrase/code-reducer/internal/config"
	"github.com/arrase/code-reducer/internal/ollama"
)

type fakeChatClient struct {
	requests []ollama.ChatRequest
	handler  func(req ollama.ChatRequest) (string, error)
}

func (f *fakeChatClient) Chat(_ context.Context, req ollama.ChatRequest) (ollama.ChatResult, error) {
	f.requests = append(f.requests, req)
	content := "## Purpose & Responsibilities\n\nProvides core functionality.\n\n## Component Roles\n\n- `file.go`: Handles core logic.\n"
	if f.handler != nil {
		var err error
		content, err = f.handler(req)
		if err != nil {
			return ollama.ChatResult{}, err
		}
	}
	return ollama.ChatResult{
		Content: content,
		Stats: ollama.CallStats{
			PromptTokens: EstimateTokens(req.System + req.User),
			EvalTokens:   EstimateTokens(content),
			DoneReason:   "stop",
		},
	}, nil
}

func (f *fakeChatClient) Stats() ollama.RunStats {
	var stats ollama.RunStats
	stats.Calls = len(f.requests)
	for _, req := range f.requests {
		stats.PromptTokens += EstimateTokens(req.System + req.User)
		stats.EvalTokens += 64
	}
	return stats
}

func writeTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func testModelProfile(numCtx int) *ollama.ModelProfile {
	return &ollama.ModelProfile{
		Name:         "test-model:latest",
		Capabilities: []string{"completion", "thinking"},
		Thinking: &ollama.ThinkingConfig{
			Values: []ollama.ThinkValue{
				*ollama.ThinkBool(false),
				*ollama.ThinkLevel("low"),
				*ollama.ThinkLevel("high"),
			},
			Default: ollama.ThinkLevel("high"),
		},
		MaxContext: 131072,
		NumCtx:     numCtx,
		ParamSources: map[string]string{
			"temperature": "parameters",
		},
	}
}

func TestSystemPromptAndPrefixBuilders(t *testing.T) {
	p1 := SystemPrompt("English", "Keep diagrams under 6 nodes.")
	p2 := SystemPrompt("English", "Keep diagrams under 6 nodes.")
	if p1 != p2 {
		t.Fatalf("SystemPrompt must be byte-identical across calls")
	}
	if !strings.Contains(p1, "Never write negative assertions") || !strings.Contains(p1, "Keep diagrams under 6 nodes.") {
		t.Errorf("unexpected SystemPrompt content:\n%s", p1)
	}

	snap := &analyze.RepoSnapshot{
		RepoName: "demo",
		RepoMap:  "Repository: demo\nModules (1):\n- . [modules/root.md]",
		Manifests: []analyze.Manifest{
			{RelPath: "go.mod", Content: "module example.com/demo\n\ngo 1.26\n"},
		},
		Modules: []*analyze.Module{
			{Path: ".", DocPath: "modules/root.md"},
		},
	}
	capsules := map[string]string{".": "Doc: modules/root.md\nFiles: main.go\nPurpose: Entrypoint."}

	globalCtx := BuildGlobalProjectContext(snap, capsules)
	archMsg := BuildGlobalUserMessage(globalCtx, DefaultArchitecturePrompt)
	qsMsg := BuildGlobalUserMessage(globalCtx, DefaultQuickstartPrompt)

	expectedPrefix := globalCtx + "\n---\n"
	if !strings.HasPrefix(archMsg, expectedPrefix) || !strings.HasPrefix(qsMsg, expectedPrefix) {
		t.Fatalf("Stage 3 user messages must share byte-identical GlobalProjectContext prefix")
	}
	if strings.TrimPrefix(archMsg, expectedPrefix) != strings.TrimSpace(DefaultArchitecturePrompt) {
		t.Errorf("unexpected architecture suffix")
	}
	if strings.TrimPrefix(qsMsg, expectedPrefix) != strings.TrimSpace(DefaultQuickstartPrompt) {
		t.Errorf("unexpected quickstart suffix")
	}

	if got := codeFence("plain text"); got != "```" {
		t.Errorf("expected ``` fence, got %q", got)
	}
	if got := codeFence("contains ```mermaid block"); got != "````" {
		t.Errorf("expected ```` fence for content with triple backticks, got %q", got)
	}
}

func TestBudgetAndStructuralSplit(t *testing.T) {
	prof := testModelProfile(32768)
	offThink := ollama.ThinkBool(false)
	lowThink := ollama.ThinkLevel("low")

	budgetOff := InputBudget(prof, offThink, "sys", "prefix")
	budgetLow := InputBudget(prof, lowThink, "sys", "prefix")
	if budgetOff <= budgetLow {
		t.Errorf("expected larger input budget when thinking is off (%d) than enabled (%d)", budgetOff, budgetLow)
	}

	var src strings.Builder
	src.WriteString("package big\n\n")
	for i := range 25 {
		src.WriteString("// Func doc comment.\n")
		src.WriteString("func Helper")
		src.WriteByte(byte('A' + i%26))
		src.WriteString("() string {\n")
		src.WriteString("\treturn \"" + strings.Repeat("x", 180) + "\"\n")
		src.WriteString("}\n\n")
	}

	file := analyze.FileInfo{
		RelPath:  "big/big.go",
		BaseName: "big.go",
		Language: "go",
		Content:  src.String(),
		Outline:  "File: big/big.go (go)\nSymbols:\n- func HelperA() string (L3)",
	}

	chunks := SplitFileStructurally(file, 400)
	if len(chunks) < 2 {
		t.Fatalf("expected oversized file to split into multiple chunks, got %d", len(chunks))
	}
	for i, ch := range chunks {
		if !strings.HasPrefix(ch, "// Static outline:\n") {
			t.Errorf("chunk %d missing prepended static outline", i)
		}
		if EstimateTokens(ch) > 450 {
			t.Errorf("chunk %d exceeded max tokens budget: %d", i, EstimateTokens(ch))
		}
	}

	smallFile := analyze.FileInfo{RelPath: "small.go", Content: "package small\nfunc A() {}\n"}
	if single := SplitFileStructurally(smallFile, 400); len(single) != 1 || single[0] != smallFile.Content {
		t.Errorf("expected small file to remain unsplit, got %d chunks", len(single))
	}
}

func TestRenderDocsAndSyncAgentsMD(t *testing.T) {
	mod := &analyze.Module{
		Path:      "internal/pipeline",
		DocPath:   "modules/internal/pipeline.md",
		DependsOn: []string{".", "internal/ollama"},
		UsedBy:    []string{"cmd"},
		Files: []analyze.FileInfo{
			{RelPath: "internal/pipeline/runner.go", BaseName: "runner.go"},
		},
		PublicSymbols: []analyze.Symbol{
			{Name: "Run", Kind: "func", Signature: "func Run(a, b string) error", File: "runner.go", Line: 42},
			{Name: "Entry", Kind: "struct", Signature: "type Entry struct { Key string `json:\"key\"` }", File: "runner.go", Line: 10},
		},
	}

	llmBody := `# Accidental H1
> **Module:** ` + "`internal/pipeline`" + `

## Purpose & Responsibilities

Coordinates deterministic analysis and staged LLM synthesis.

## Component Roles

- ` + "`runner.go`" + `: Executes the 5-stage pipeline sequentially.

## Public API

Should be stripped and replaced deterministically.
`

	rendered := RenderModuleDoc(mod, llmBody)
	if strings.Count(rendered, "# Module: internal/pipeline") != 1 {
		t.Errorf("expected single deterministic H1, got:\n%s", rendered)
	}
	if strings.Contains(rendered, "Accidental H1") || strings.Contains(rendered, "Should be stripped") {
		t.Errorf("expected accidental H1 and duplicate Public API to be stripped:\n%s", rendered)
	}
	if !strings.Contains(rendered, "[`.`](../root.md)") || !strings.Contains(rendered, "[`internal/ollama`](ollama.md)") {
		t.Errorf("expected relative dependency links in provenance header:\n%s", rendered)
	}
	if !strings.Contains(rendered, "[`cmd`](../cmd.md)") {
		t.Errorf("expected relative Used By link:\n%s", rendered)
	}
	if !strings.Contains(rendered, "| `Run` | func | `func Run(a, b string) error` | `runner.go:42` |") {
		t.Errorf("expected deterministic Public API table:\n%s", rendered)
	}
	if !strings.Contains(rendered, "| `Entry` | struct | ``type Entry struct { Key string `json:\"key\"` }`` | `runner.go:10` |") {
		t.Errorf("expected double-backtick fence for struct tag signature:\n%s", rendered)
	}
	if got := inlineCode("`raw`"); got != "`` `raw` ``" {
		t.Errorf("expected space-padded double-backtick span, got %q", got)
	}

	purpose := ExtractModulePurpose(llmBody)
	if purpose != "Coordinates deterministic analysis and staged LLM synthesis." {
		t.Errorf("unexpected purpose: %q", purpose)
	}

	capsule := ExtractModuleCapsule(mod, llmBody)
	if !strings.Contains(capsule, "Files: internal/pipeline/runner.go") || !strings.Contains(capsule, "runner.go") {
		t.Errorf("unexpected capsule:\n%s", capsule)
	}

	// Verify Stage 3 capsule preserves full Component Roles and Invariants beyond Stage 2 dep cap.
	longRoles := strings.Repeat("- `file.go`: Handles a detailed CLI subcommand and flag contract with explicit behavior.\n", 22)
	longBody := "## Purpose & Responsibilities\n\nCLI surface.\n\n## Component Roles\n\n" + longRoles +
		"- `cache.go`: Exposes cache stats and cache clean subcommands.\n\n" +
		"## Design Decisions, Invariants & Gotchas\n\n- Inline setup requires an interactive TTY.\n"
	globalCap := ExtractModuleCapsule(mod, longBody)
	depCap := extractDepCapsule(mod, longBody)
	if !strings.Contains(globalCap, "Inline setup requires an interactive TTY.") {
		t.Errorf("expected Stage 3 capsule to preserve invariants beyond 1500 runes, got len=%d:\n%s", len([]rune(globalCap)), globalCap)
	}
	if len([]rune(depCap)) > maxDepCapsuleRunes {
		t.Errorf("expected Stage 2 dep capsule <= %d runes, got %d", maxDepCapsuleRunes, len([]rune(depCap)))
	}

	snap := &analyze.RepoSnapshot{
		RepoName:          "demo",
		ModuleRoot:        "example.com/demo",
		Modules:           []*analyze.Module{mod},
		ModuleByPath:      map[string]*analyze.Module{mod.Path: mod},
		DependencyMermaid: "flowchart LR\n    m0[\"cmd\"]\n    m1[\"internal/pipeline\"]\n    m0 --> m1",
	}

	archDoc := RenderArchitectureDoc(snap, "# Dup\n\n## Module Dependency Graph\nold\n\n## System Overview\nOverview text.")
	if strings.Contains(archDoc, "\nold\n") || !strings.Contains(archDoc, "m0 --> m1") || !strings.Contains(archDoc, "## System Overview") {
		t.Errorf("unexpected architecture doc:\n%s", archDoc)
	}

	idxDoc := RenderIndexDoc(snap, map[string]string{mod.Path: purpose})
	if !strings.Contains(idxDoc, "[modules/internal/pipeline.md](modules/internal/pipeline.md)") || !strings.Contains(idxDoc, "m0 --> m1") {
		t.Errorf("unexpected index doc:\n%s", idxDoc)
	}

	// Test SyncAgentsMD idempotence and custom user content preservation.
	tmp := t.TempDir()
	if err := SyncAgentsMD(tmp, "wiki"); err != nil {
		t.Fatalf("SyncAgentsMD fresh failed: %v", err)
	}
	firstBytes, err := os.ReadFile(filepath.Join(tmp, "AGENTS.md"))
	if err != nil {
		t.Fatalf("read AGENTS.md: %v", err)
	}
	if !strings.Contains(string(firstBytes), "wiki/index.md") || !strings.Contains(string(firstBytes), "wiki/architecture.md") {
		t.Errorf("missing expected links in AGENTS.md:\n%s", string(firstBytes))
	}

	// Add custom note above managed block, then update docsDir to "docs".
	custom := "# Custom Team Rules\n\nAlways run tests.\n\n" + string(firstBytes)
	writeTestFile(t, tmp, "AGENTS.md", custom)
	if err := SyncAgentsMD(tmp, "docs"); err != nil {
		t.Fatalf("SyncAgentsMD update failed: %v", err)
	}
	secondBytes, err := os.ReadFile(filepath.Join(tmp, "AGENTS.md"))
	if err != nil {
		t.Fatalf("read updated AGENTS.md: %v", err)
	}
	if !strings.Contains(string(secondBytes), "Always run tests.") || !strings.Contains(string(secondBytes), "docs/index.md") || strings.Contains(string(secondBytes), "wiki/index.md") {
		t.Errorf("SyncAgentsMD failed to preserve user rules and update docsDir:\n%s", string(secondBytes))
	}
}

func TestFinalizeMarkdownAndPruneDocs(t *testing.T) {
	modOllama := &analyze.Module{Path: "internal/ollama", DocPath: "modules/internal/ollama.md"}
	modCmd := &analyze.Module{Path: "cmd", DocPath: "modules/cmd.md"}
	snap := &analyze.RepoSnapshot{
		Modules: []*analyze.Module{modOllama, modCmd},
		ModuleByPath: map[string]*analyze.Module{
			"internal/ollama": modOllama,
			"cmd":             modCmd,
		},
	}
	validDocs := map[string]struct{}{
		"index.md":                   {},
		"architecture.md":            {},
		"quickstart.md":              {},
		"modules/internal/ollama.md": {},
		"modules/cmd.md":             {},
	}

	input := `# System Architecture

See [Ollama](internal/ollama/README.md#client), [CMD](wiki/modules/cmd.md), [Ghost](modules/does-not-exist.md), and [External](https://example.com).
Inline code ` + "`[keep](broken.md)`" + ` must stay intact.

` + "```mermaid" + `
flowchart TD
    A[parse(input)] --> B[The end]
    B --> C["record visible at <key>.json"]
    C --> D[read <file>]
    D --> end[Done]
` + "```" + `

` + "```mermaid" + `
notADiagram
    broken -> syntax
` + "```" + `

` + "```mermaid" + `
flowchart TD
    A[unclosed
` + "```" + `
`

	got := FinalizeMarkdown(input, "architecture.md", "wiki", validDocs, snap)
	if !strings.Contains(got, "[Ollama](modules/internal/ollama.md#client)") {
		t.Errorf("expected normalized legacy README link:\n%s", got)
	}
	if !strings.Contains(got, "[CMD](modules/cmd.md)") {
		t.Errorf("expected wiki/ prefix stripped:\n%s", got)
	}
	if strings.Contains(got, "does-not-exist.md") || !strings.Contains(got, "Ghost") {
		t.Errorf("expected broken link stripped to plain label:\n%s", got)
	}
	if !strings.Contains(got, "[External](https://example.com)") {
		t.Errorf("expected external link preserved:\n%s", got)
	}
	if !strings.Contains(got, "`[keep](broken.md)`") {
		t.Errorf("expected inline code span untouched:\n%s", got)
	}
	if !strings.Contains(got, `A["parse(input)"] --> B[The end]`) {
		t.Errorf("expected special-char label quoted without corrupting 'The end':\n%s", got)
	}
	if !strings.Contains(got, `B --> C["record visible at &lt;key&gt;.json"]`) {
		t.Errorf("expected angle brackets inside already-quoted Mermaid label to be escaped:\n%s", got)
	}
	if !strings.Contains(got, `C --> D["read &lt;file&gt;"]`) {
		t.Errorf("expected angle brackets inside unquoted Mermaid label to be quoted and escaped:\n%s", got)
	}
	if !strings.Contains(got, `D --> endNode[Done]`) {
		t.Errorf("expected bare 'end' node ID rewritten to 'endNode':\n%s", got)
	}
	if strings.Contains(got, "notADiagram") || strings.Contains(got, "A[unclosed") {
		t.Errorf("expected broken Mermaid blocks to be dropped:\n%s", got)
	}

	// Test PruneDocs removes stale docs, empty dirs, and legacy state files.
	tmp := t.TempDir()
	writeTestFile(t, tmp, "wiki/.metadata.json", "{}")
	writeTestFile(t, tmp, "wiki/.lock", "123")
	writeTestFile(t, tmp, "wiki/modules/internal/ollama.md", "# kept")
	writeTestFile(t, tmp, "wiki/modules/internal/engine/README.md", "# stale")
	writeTestFile(t, tmp, "wiki/modules/README.md", "# stale root")

	pruned, err := PruneDocs(tmp, "wiki", validDocs)
	if err != nil {
		t.Fatalf("PruneDocs failed: %v", err)
	}
	if len(pruned) != 4 {
		t.Fatalf("expected 4 pruned items, got %v", pruned)
	}
	if _, err := os.Stat(filepath.Join(tmp, "wiki/modules/internal/ollama.md")); err != nil {
		t.Errorf("valid doc should not be pruned: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tmp, "wiki/modules/internal/engine")); !os.IsNotExist(err) {
		t.Errorf("empty legacy directory should be removed")
	}
}

func TestRunnerEndToEndAndCaching(t *testing.T) {
	tmp := t.TempDir()
	writeTestFile(t, tmp, "go.mod", "module example.com/demo\n\ngo 1.26.11\n")
	writeTestFile(t, tmp, "pkg/core/core.go", "package core\n\n// Version returns app version.\nfunc Version() string { return \"v1\" }\n")
	writeTestFile(t, tmp, "pkg/app/app.go", "package app\n\nimport \"example.com/demo/pkg/core\"\n\nfunc Run() string { return core.Version() }\n")
	writeTestFile(t, tmp, "main.go", "package main\n\nimport \"example.com/demo/pkg/app\"\n\nfunc main() { _ = app.Run() }\n")
	writeTestFile(t, tmp, "wiki/.metadata.json", `{"legacy":true}`)
	writeTestFile(t, tmp, "wiki/modules/old/README.md", "# old")

	cfg := config.Default()
	cfg.Model = "test-model:latest"

	client1 := &fakeChatClient{
		handler: func(req ollama.ChatRequest) (string, error) {
			if strings.Contains(req.User, DefaultArchitecturePrompt) {
				return "## System Overview\n\nDemo architecture.\n\n## Module Boundaries & Ownership\n\nClear layers.\n", nil
			}
			if strings.Contains(req.User, DefaultQuickstartPrompt) {
				return "## Prerequisites & Stack\n\nGo 1.26.11.\n\n## Task Routing\n\n| Task | Source Files | Module Doc |\n| --- | --- | --- |\n| Core | `pkg/core/core.go` | [modules/pkg/core.md](modules/pkg/core.md) |\n", nil
			}
			return "## Purpose & Responsibilities\n\nImplements module behavior.\n\n## Key Flows & Interactions\n\nLinear execution.\n\n## Design Decisions, Invariants & Gotchas\n\n- Deterministic output.\n\n## Component Roles\n\n- `file.go`: Primary logic.\n", nil
		},
	}

	var logBuf bytes.Buffer
	res1, err := Run(context.Background(), RunOptions{
		RepoRoot: tmp,
		Config:   cfg,
		Out:      &logBuf,
		Profile:  testModelProfile(32768),
		Client:   client1,
	})
	if err != nil {
		t.Fatalf("first Run failed: %v", err)
	}

	// Fast path: 0 Stage 1 calls, 3 module calls + 2 global calls = 5 LLM calls.
	if res1.FileCache.Misses != 0 || res1.FileCache.Hits != 0 {
		t.Errorf("expected Stage 1 fast-path skip, got file cache %+v", res1.FileCache)
	}
	if res1.ModuleCache.Misses != 3 || res1.GlobalCache.Misses != 2 {
		t.Errorf("expected 3 module misses and 2 global misses, got mod=%+v global=%+v", res1.ModuleCache, res1.GlobalCache)
	}
	if len(client1.requests) != 5 {
		t.Fatalf("expected 5 total LLM calls, got %d", len(client1.requests))
	}

	// Verify KV-cache invariants: byte-identical System prompt on ALL calls,
	// topological order in Stage 2 (pkg/core -> pkg/app -> .), and identical Stage 3 prefix.
	sys0 := client1.requests[0].System
	for i, req := range client1.requests {
		if req.System != sys0 {
			t.Errorf("request %d System prompt diverged from request 0", i)
		}
		if req.Think.String() != "low" {
			t.Errorf("request %d expected synth think 'low', got %s", i, req.Think.String())
		}
	}
	if !strings.Contains(client1.requests[0].User, "Module: pkg/core") ||
		!strings.Contains(client1.requests[1].User, "Module: pkg/app") ||
		!strings.Contains(client1.requests[2].User, "Module: .") {
		t.Errorf("Stage 2 did not run in topological order (pkg/core -> pkg/app -> .)")
	}
	archUser := client1.requests[3].User
	qsUser := client1.requests[4].User
	archPrefix, _, _ := strings.Cut(archUser, "\n---\n")
	qsPrefix, _, _ := strings.Cut(qsUser, "\n---\n")
	if archPrefix != qsPrefix {
		t.Errorf("Stage 3 architecture.md and quickstart.md did not share byte-identical GlobalProjectContext prefix")
	}

	// Verify outputs written, legacy files pruned, .gitignore updated, AGENTS.md synced.
	for _, rel := range []string{
		"wiki/index.md",
		"wiki/architecture.md",
		"wiki/quickstart.md",
		"wiki/modules/root.md",
		"wiki/modules/pkg/core.md",
		"wiki/modules/pkg/app.md",
		"AGENTS.md",
	} {
		if _, err := os.Stat(filepath.Join(tmp, filepath.FromSlash(rel))); err != nil {
			t.Errorf("expected %s to exist: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(tmp, "wiki/.metadata.json")); !os.IsNotExist(err) {
		t.Errorf("expected legacy wiki/.metadata.json to be pruned")
	}
	gitignoreBytes, err := os.ReadFile(filepath.Join(tmp, ".gitignore"))
	if err != nil || !strings.Contains(string(gitignoreBytes), ".code-reducer/") {
		t.Errorf("expected .gitignore to include .code-reducer/, got %q (err=%v)", string(gitignoreBytes), err)
	}

	// Second run: 100% cache hits, 0 LLM calls.
	client2 := &fakeChatClient{}
	res2, err := Run(context.Background(), RunOptions{
		RepoRoot: tmp,
		Config:   cfg,
		Profile:  testModelProfile(32768),
		Client:   client2,
	})
	if err != nil {
		t.Fatalf("second Run failed: %v", err)
	}
	if len(client2.requests) != 0 || res2.ModuleCache.Hits != 3 || res2.GlobalCache.Hits != 2 {
		t.Errorf("expected 100%% cache hit on second run, got calls=%d mod=%+v global=%+v",
			len(client2.requests), res2.ModuleCache, res2.GlobalCache)
	}

	// Edit ONLY quickstart prompt override -> ONLY quickstart.md misses!
	cfgQuick := cfg
	cfgQuick.Prompts.Quickstart = "Custom quickstart prompt"
	client3 := &fakeChatClient{}
	res3, err := Run(context.Background(), RunOptions{
		RepoRoot: tmp,
		Config:   cfgQuick,
		Profile:  testModelProfile(32768),
		Client:   client3,
	})
	if err != nil {
		t.Fatalf("third Run failed: %v", err)
	}
	if len(client3.requests) != 1 || res3.ModuleCache.Hits != 3 || res3.GlobalCache.Hits != 1 || res3.GlobalCache.Misses != 1 {
		t.Errorf("expected only quickstart.md cache miss, got calls=%d mod=%+v global=%+v",
			len(client3.requests), res3.ModuleCache, res3.GlobalCache)
	}

	// Force run bypasses cache reads and invokes all 5 calls.
	client4 := &fakeChatClient{}
	res4, err := Run(context.Background(), RunOptions{
		RepoRoot: tmp,
		Config:   cfg,
		Force:    true,
		Profile:  testModelProfile(32768),
		Client:   client4,
	})
	if err != nil {
		t.Fatalf("force Run failed: %v", err)
	}
	if len(client4.requests) != 5 || res4.ModuleCache.Hits != 0 || res4.GlobalCache.Hits != 0 {
		t.Errorf("expected Force=true to bypass cache, got calls=%d", len(client4.requests))
	}
}

func TestRunnerOversizedStage1Batching(t *testing.T) {
	tmp := t.TempDir()
	writeTestFile(t, tmp, "go.mod", "module example.com/big\n\ngo 1.26.11\n")

	var bigSrc strings.Builder
	bigSrc.WriteString("package big\n\n")
	for i := range 40 {
		bigSrc.WriteString("func F")
		bigSrc.WriteByte(byte('A' + i%26))
		bigSrc.WriteString("() string { return \"" + strings.Repeat("z", 220) + "\" }\n\n")
	}
	writeTestFile(t, tmp, "big/large.go", bigSrc.String())
	writeTestFile(t, tmp, "small/small.go", "package small\n\nfunc Ok() {}\n")

	cfg := config.Default()
	cfg.Model = "test-model:latest"

	client := &fakeChatClient{}
	// Small NumCtx forces big/ into Stage 1 (with multi-chunk split + consolidation) while small/ takes fast path.
	res, err := Run(context.Background(), RunOptions{
		RepoRoot: tmp,
		Config:   cfg,
		Profile:  testModelProfile(4096),
		Client:   client,
	})
	if err != nil {
		t.Fatalf("oversized Run failed: %v", err)
	}

	if res.FileCache.Misses != 1 {
		t.Fatalf("expected 1 Stage 1 file brief miss for big/large.go, got %+v", res.FileCache)
	}
	if len(client.requests) < 6 {
		t.Fatalf("expected multi-chunk Stage 1 + consolidation + 2 modules + 2 globals, got %d calls", len(client.requests))
	}

	// Verify phase batching: ALL Stage 1 calls use extractThink=false consecutively BEFORE
	// ANY Stage 2/3 call uses synthThink=low (at most 1 think transition in the entire run).
	transitions := 0
	for i := 1; i < len(client.requests); i++ {
		if client.requests[i].Think.String() != client.requests[i-1].Think.String() {
			transitions++
		}
	}
	if transitions != 1 {
		t.Errorf("expected exactly 1 think transition (Stage 1 false -> Stage 2/3 low), got %d", transitions)
	}
	if client.requests[0].Think.String() != "false" {
		t.Errorf("expected first call (Stage 1) to use think=false, got %s", client.requests[0].Think.String())
	}
	if client.requests[len(client.requests)-1].Think.String() != "low" {
		t.Errorf("expected final call (Stage 3) to use think=low, got %s", client.requests[len(client.requests)-1].Think.String())
	}
}
