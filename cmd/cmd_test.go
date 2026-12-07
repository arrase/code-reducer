package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arrase/code-reducer/internal/cache"
	"github.com/arrase/code-reducer/internal/config"
)

func resetFlags() {
	modelFlag = ""
	ollamaURLFlag = ""
	numCtxFlag = ""
	effortFlag = ""
	docsDirFlag = ""
	languageFlag = ""
	generateForceFlag = false
	generateExtractEffortFlag = ""
	searchPathHintsFlag = nil
	searchLimitFlag = 5
	readSectionFlag = ""
}

func chdirTemp(t *testing.T, dir string) {
	t.Helper()
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir %s: %v", dir, err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origDir)
		RootCmd.SetOut(nil)
		RootCmd.SetErr(nil)
		RootCmd.SetIn(nil)
		resetFlags()
	})
}

func newFakeOllamaServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/tags":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{
						"name": "qwen4:35b-a3b",
						"size": int64(36_980_000_000),
						"details": map[string]any{
							"parameter_size":     "56.4B",
							"quantization_level": "Q4_K_M",
						},
					},
				},
			})
		case "/api/show":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"capabilities": []string{"completion", "thinking"},
				"thinking": map[string]any{
					"values":  []any{false, "low", "high"},
					"default": "high",
				},
				"parameters": "temperature 1\ntop_p 0.95\n",
				"model_info": map[string]any{
					"qwen4exp.context_length": 1048576,
				},
			})
		case "/api/chat":
			enc := json.NewEncoder(w)
			_ = enc.Encode(map[string]any{
				"message": map[string]any{
					"role":    "assistant",
					"content": "## Purpose & Responsibilities\n\nGenerated test documentation.\n\n## Component Roles\n\n- `main.go`: Entrypoint.\n",
				},
				"done": false,
			})
			_ = enc.Encode(map[string]any{
				"message":              map[string]any{"role": "assistant", "content": ""},
				"done":                 true,
				"done_reason":          "stop",
				"prompt_eval_count":    120,
				"eval_count":           30,
				"load_duration":        int64(10_000_000),
				"prompt_eval_duration": int64(20_000_000),
				"eval_duration":        int64(500_000_000),
			})
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestRootFlags(t *testing.T) {
	resetFlags()
	t.Cleanup(resetFlags)

	var out bytes.Buffer
	RootCmd.SetOut(&out)
	RootCmd.SetArgs([]string{
		"--model", "qwen4:35b-a3b",
		"--ollama-url", "http://127.0.0.1:11434",
		"--num-ctx", "32768",
		"--effort", "low",
		"--docs-dir", "docs",
		"--language", "Spanish",
		"help",
	})
	if err := RootCmd.Execute(); err != nil {
		t.Fatalf("RootCmd help failed: %v", err)
	}

	flags := cliFlags("off")
	if flags.Model != "qwen4:35b-a3b" ||
		flags.OllamaURL != "http://127.0.0.1:11434" ||
		flags.NumCtx != "32768" ||
		flags.ReasoningEffort != "low" ||
		flags.ExtractReasoningEffort != "off" ||
		flags.DocsDir != "docs" ||
		flags.Language != "Spanish" {
		t.Errorf("unexpected resolved CLI flags: %+v", flags)
	}
}

func TestSetupFlowWithFakeOllama(t *testing.T) {
	srv := newFakeOllamaServer(t)
	defer srv.Close()

	tmp := t.TempDir()
	input := strings.Join([]string{
		srv.URL,     // Ollama URL
		"1",         // Select model #1 from /api/tags
		"auto",      // num_ctx
		"low",       // reasoning_effort
		"off",       // extract_reasoning_effort
		"wiki",      // docs_dir
		"English",   // language
		"tmp, dist", // ignores
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := RunSetupFlow(context.Background(), tmp, strings.NewReader(input), &out); err != nil {
		t.Fatalf("RunSetupFlow failed: %v", err)
	}

	output := out.String()
	if !strings.Contains(output, "[1] qwen4:35b-a3b") {
		t.Errorf("expected model list in setup output:\n%s", output)
	}
	if !strings.Contains(output, "ctx=32768/1048576") || !strings.Contains(output, "Thinking: values=[false, low, high]") {
		t.Errorf("expected inspected profile summary in setup output:\n%s", output)
	}

	cfg, err := config.Load(tmp)
	if err != nil {
		t.Fatalf("load saved config: %v", err)
	}
	if cfg.Model != "qwen4:35b-a3b" || cfg.OllamaURL != srv.URL || cfg.NumCtx != "auto" || cfg.ReasoningEffort != "low" || cfg.ExtractReasoningEffort != "off" {
		t.Errorf("unexpected saved config: %+v", cfg)
	}
	if len(cfg.Ignore) != 2 || cfg.Ignore[0] != "tmp" || cfg.Ignore[1] != "dist" {
		t.Errorf("unexpected ignore list: %v", cfg.Ignore)
	}
}

func TestGenerateSearchReadAndCacheCommands(t *testing.T) {
	srv := newFakeOllamaServer(t)
	defer srv.Close()

	tmp := t.TempDir()
	initGit := exec.Command("git", "init")
	initGit.Dir = tmp
	if out, err := initGit.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v (%s)", err, string(out))
	}

	if err := os.WriteFile(filepath.Join(tmp, "go.mod"), []byte("module example.com/cli\n\ngo 1.26.11\n"), 0644); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0644); err != nil {
		t.Fatalf("write main.go: %v", err)
	}
	if err := config.Save(tmp, config.Config{
		Model:     "qwen4:35b-a3b",
		OllamaURL: srv.URL,
	}); err != nil {
		t.Fatalf("save config: %v", err)
	}

	chdirTemp(t, tmp)

	// 1. Empty cache stats before generate.
	var emptyStatsBuf bytes.Buffer
	RootCmd.SetOut(&emptyStatsBuf)
	RootCmd.SetArgs([]string{"cache", "stats"})
	if err := RootCmd.Execute(); err != nil {
		t.Fatalf("cache stats failed: %v", err)
	}
	if !strings.Contains(emptyStatsBuf.String(), "Cache is empty") {
		t.Errorf("expected empty cache message, got:\n%s", emptyStatsBuf.String())
	}

	// 2. First generate run.
	var genBuf1 bytes.Buffer
	RootCmd.SetOut(&genBuf1)
	RootCmd.SetArgs([]string{"generate"})
	if err := RootCmd.Execute(); err != nil {
		t.Fatalf("generate failed: %v", err)
	}
	if !strings.Contains(genBuf1.String(), "Done: wrote 4 doc(s)") || !strings.Contains(genBuf1.String(), "3 calls") {
		t.Errorf("unexpected first generate output:\n%s", genBuf1.String())
	}

	// 3. Second generate run hits 100% disk cache.
	var genBuf2 bytes.Buffer
	RootCmd.SetOut(&genBuf2)
	RootCmd.SetArgs([]string{"generate"})
	if err := RootCmd.Execute(); err != nil {
		t.Fatalf("second generate failed: %v", err)
	}
	if !strings.Contains(genBuf2.String(), "0 calls") || !strings.Contains(genBuf2.String(), "module=1/1 hits") {
		t.Errorf("expected cached generate output:\n%s", genBuf2.String())
	}

	// 4. Search & Read (including -s flag).
	var searchBuf bytes.Buffer
	RootCmd.SetOut(&searchBuf)
	RootCmd.SetArgs([]string{"search", "-p", "main.go", "-n", "3", "Generated test documentation"})
	if err := RootCmd.Execute(); err != nil {
		t.Fatalf("search failed: %v", err)
	}
	if !strings.Contains(searchBuf.String(), "modules/root.md#purpose--responsibilities") {
		t.Errorf("expected modules/root.md section in search output:\n%s", searchBuf.String())
	}

	var readBuf bytes.Buffer
	RootCmd.SetOut(&readBuf)
	RootCmd.SetArgs([]string{"read", "modules/root.md", "-s", "Component Roles"})
	if err := RootCmd.Execute(); err != nil {
		t.Fatalf("read -s failed: %v", err)
	}
	if !strings.HasPrefix(readBuf.String(), "## Component Roles") || !strings.Contains(readBuf.String(), "Entrypoint.") {
		t.Errorf("unexpected read -s output:\n%s", readBuf.String())
	}

	// 5. Cache stats populated, then cache clean.
	var statsBuf bytes.Buffer
	RootCmd.SetOut(&statsBuf)
	RootCmd.SetArgs([]string{"cache", "stats"})
	if err := RootCmd.Execute(); err != nil {
		t.Fatalf("cache stats failed: %v", err)
	}
	if !strings.Contains(statsBuf.String(), "Entries: 3") {
		t.Errorf("expected 3 cached entries in stats:\n%s", statsBuf.String())
	}

	var cleanBuf bytes.Buffer
	RootCmd.SetOut(&cleanBuf)
	RootCmd.SetArgs([]string{"cache", "clean"})
	if err := RootCmd.Execute(); err != nil {
		t.Fatalf("cache clean failed: %v", err)
	}
	if !strings.Contains(cleanBuf.String(), "Removed 3 cached entries.") {
		t.Errorf("unexpected cache clean output:\n%s", cleanBuf.String())
	}

	store, err := cache.Open(tmp)
	if err != nil {
		t.Fatalf("open cache: %v", err)
	}
	after, err := store.Stats()
	if err != nil || after.Entries != 0 {
		t.Errorf("expected 0 entries after clean, got %+v (err=%v)", after, err)
	}
}
