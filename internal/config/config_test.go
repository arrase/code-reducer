package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arrase/code-reducer/internal/ollama"
)

func TestSaveMinimalYAMLOmitsEmptyOptionalSections(t *testing.T) {
	dir := t.TempDir()
	cfg := Default()
	cfg.Model = "qwen4:35b-a3b"

	if err := Save(dir, cfg); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if !Exists(dir) {
		t.Fatal("expected config file to exist")
	}

	raw, err := os.ReadFile(Path(dir))
	if err != nil {
		t.Fatalf("read saved yaml: %v", err)
	}
	text := string(raw)

	for _, forbidden := range []string{"ignore:", "sampling:", "extra_instructions:", "prompts:"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("minimal saved YAML should omit %q, got:\n%s", forbidden, text)
		}
	}
	if !strings.Contains(text, "model: qwen4:35b-a3b") {
		t.Errorf("saved YAML missing model field:\n%s", text)
	}

	loaded, err := Load(dir)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if loaded.Model != "qwen4:35b-a3b" || loaded.NumCtx != "auto" || loaded.ReasoningEffort != "low" || loaded.ExtractReasoningEffort != "off" {
		t.Fatalf("roundtrip mismatch: %+v", loaded)
	}
}

func TestLoadAcceptsYAMLIntAndStringNumCtx(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want string
	}{
		{name: "unquoted int", yaml: "model: m\nnum_ctx: 32768\n", want: "32768"},
		{name: "quoted int", yaml: "model: m\nnum_ctx: \"16384\"\n", want: "16384"},
		{name: "auto keyword", yaml: "model: m\nnum_ctx: auto\n", want: "auto"},
		{name: "max keyword", yaml: "model: m\nnum_ctx: max\n", want: "max"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, ConfigFileName), []byte(tc.yaml), 0600); err != nil {
				t.Fatalf("write yaml: %v", err)
			}

			resolved, err := Resolve(dir, CLIFlags{})
			if err != nil {
				t.Fatalf("Resolve failed: %v", err)
			}
			if resolved.NumCtx != tc.want {
				t.Fatalf("NumCtx = %q, want %q", resolved.NumCtx, tc.want)
			}
		})
	}
}

func TestResolveFourTierPrecedence(t *testing.T) {
	dir := t.TempDir()

	// Clear env vars that might exist in the developer's environment.
	for _, k := range []string{
		EnvModel, EnvOllamaURL, EnvOllamaHost, EnvNumCtx,
		EnvKeepAlive, EnvReasoningEffort, EnvExtractReasoningEffort,
		EnvDocsDir, EnvLanguage,
	} {
		t.Setenv(k, "")
	}

	// Tier 4: Defaults (no config file, no env, no flags).
	defCfg, err := Resolve(dir, CLIFlags{})
	if err != nil {
		t.Fatalf("Resolve defaults failed: %v", err)
	}
	if defCfg.OllamaURL != DefaultOllamaURL || defCfg.NumCtx != DefaultNumCtx ||
		defCfg.KeepAlive != DefaultKeepAlive || defCfg.ReasoningEffort != DefaultReasoningEffort ||
		defCfg.ExtractReasoningEffort != DefaultExtractReasoningEffort ||
		defCfg.DocsDir != DefaultDocsDir || defCfg.Language != DefaultLanguage {
		t.Fatalf("unexpected defaults: %+v", defCfg)
	}

	// Tier 3: .code-reducer.yaml overrides defaults (including explicit zero sampling param).
	temp := 0.7
	minP := 0.0
	yamlCfg := Config{
		Model:                  "yaml-model",
		OllamaURL:              "http://yaml-host:11434",
		NumCtx:                 "16384",
		KeepAlive:              "20m",
		ReasoningEffort:        "medium",
		ExtractReasoningEffort: "low",
		DocsDir:                "docs/",
		Language:               "Spanish",
		Ignore:                 []string{"dist", "dist", "  ", "build"},
		Sampling:               ollama.SamplingParams{Temperature: &temp, MinP: &minP},
		ExtraInstructions:      "Prefer tables.",
		Prompts:                PromptOverrides{Module: "Custom module prompt"},
	}
	if err := Save(dir, yamlCfg); err != nil {
		t.Fatalf("Save yamlCfg: %v", err)
	}

	tier3, err := Resolve(dir, CLIFlags{})
	if err != nil {
		t.Fatalf("Resolve tier 3 failed: %v", err)
	}
	if tier3.Model != "yaml-model" || tier3.OllamaURL != "http://yaml-host:11434" ||
		tier3.NumCtx != "16384" || tier3.KeepAlive != "20m" ||
		tier3.ReasoningEffort != "medium" || tier3.ExtractReasoningEffort != "low" ||
		tier3.DocsDir != "docs" || tier3.Language != "Spanish" ||
		len(tier3.Ignore) != 2 || tier3.Sampling.Temperature == nil || *tier3.Sampling.Temperature != 0.7 ||
		tier3.Sampling.MinP == nil || *tier3.Sampling.MinP != 0 ||
		tier3.Prompts.Module != "Custom module prompt" {
		t.Fatalf("unexpected tier 3 config: %+v", tier3)
	}

	// Tier 2: Env vars override YAML (including OLLAMA_HOST normalization & CODE_REDUCER_OLLAMA_URL priority).
	t.Setenv(EnvModel, "env-model")
	t.Setenv(EnvOllamaHost, "127.0.0.1:11435")
	t.Setenv(EnvNumCtx, "max")
	t.Setenv(EnvReasoningEffort, "high")
	t.Setenv(EnvLanguage, "French")

	tier2Host, err := Resolve(dir, CLIFlags{})
	if err != nil {
		t.Fatalf("Resolve tier 2 (OLLAMA_HOST) failed: %v", err)
	}
	if tier2Host.Model != "env-model" || tier2Host.OllamaURL != "http://127.0.0.1:11435" ||
		tier2Host.NumCtx != "max" || tier2Host.ReasoningEffort != "high" || tier2Host.Language != "French" {
		t.Fatalf("unexpected tier 2 config: %+v", tier2Host)
	}

	t.Setenv(EnvOllamaURL, "https://ollama.internal/")
	tier2URL, err := Resolve(dir, CLIFlags{})
	if err != nil {
		t.Fatalf("Resolve tier 2 (CODE_REDUCER_OLLAMA_URL) failed: %v", err)
	}
	if tier2URL.OllamaURL != "https://ollama.internal" {
		t.Fatalf("CODE_REDUCER_OLLAMA_URL should override OLLAMA_HOST, got %q", tier2URL.OllamaURL)
	}

	// Tier 1: CLI flags override env vars and YAML.
	tier1, err := Resolve(dir, CLIFlags{
		Model:           "flag-model",
		OllamaURL:       "http://flag-host:11434/",
		NumCtx:          "65536",
		ReasoningEffort: "off",
		Language:        "German",
	})
	if err != nil {
		t.Fatalf("Resolve tier 1 failed: %v", err)
	}
	if tier1.Model != "flag-model" || tier1.OllamaURL != "http://flag-host:11434" ||
		tier1.NumCtx != "65536" || tier1.ReasoningEffort != "off" || tier1.Language != "German" {
		t.Fatalf("unexpected tier 1 config: %+v", tier1)
	}
}

func TestResolveValidationErrors(t *testing.T) {
	t.Run("invalid num_ctx in flag", func(t *testing.T) {
		_, err := Resolve(t.TempDir(), CLIFlags{NumCtx: "invalid"})
		if err == nil {
			t.Fatal("expected error for invalid num_ctx")
		}
	})

	t.Run("zero num_ctx in env", func(t *testing.T) {
		t.Setenv(EnvNumCtx, "0")
		_, err := Resolve(t.TempDir(), CLIFlags{})
		if err == nil {
			t.Fatal("expected error for zero num_ctx")
		}
	})

	t.Run("corrupted yaml fails fast", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(Path(dir), []byte("model: [unclosed"), 0600); err != nil {
			t.Fatalf("write bad yaml: %v", err)
		}
		if _, err := Resolve(dir, CLIFlags{}); err == nil {
			t.Fatal("expected error for invalid YAML")
		}
	})
}

func TestNormalizeOllamaURL(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"", DefaultOllamaURL},
		{":11434", "http://localhost:11434"},
		{"localhost:11434/", "http://localhost:11434"},
		{"127.0.0.1:11435", "http://127.0.0.1:11435"},
		{"[::1]:11434", "http://[::1]:11434"},
		{"ollama.example.com:11434", "https://ollama.example.com:11434"},
		{"http://192.168.1.10:11434/", "http://192.168.1.10:11434"},
	}
	for _, tc := range cases {
		if got := normalizeOllamaURL(tc.raw); got != tc.want {
			t.Errorf("normalizeOllamaURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}
