package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type CLIFlags struct {
	Model                  string
	OllamaURL              string
	NumCtx                 string
	KeepAlive              string
	ReasoningEffort        string
	ExtractReasoningEffort string
	DocsDir                string
	Language               string
}

func Resolve(repoRoot string, flags CLIFlags) (Config, error) {
	cfg := Default()

	fileCfg, err := Load(repoRoot)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Config{}, fmt.Errorf("load configuration: %w", err)
	}
	if err == nil {
		mergeFileConfig(&cfg, fileCfg)
	}

	applyEnv(&cfg)
	applyFlags(&cfg, flags)

	cfg.Model = strings.TrimSpace(cfg.Model)
	cfg.OllamaURL = normalizeOllamaURL(cfg.OllamaURL)
	cfg.KeepAlive = strings.TrimSpace(cfg.KeepAlive)
	cfg.ReasoningEffort = strings.TrimSpace(cfg.ReasoningEffort)
	cfg.ExtractReasoningEffort = strings.TrimSpace(cfg.ExtractReasoningEffort)
	cfg.Language = strings.TrimSpace(cfg.Language)
	cfg.DocsDir = filepath.ToSlash(filepath.Clean(strings.TrimSpace(cfg.DocsDir)))
	cfg.Ignore = deduplicate(cfg.Ignore)

	numCtx, err := normalizeNumCtx(cfg.NumCtx)
	if err != nil {
		return Config{}, err
	}
	cfg.NumCtx = numCtx

	return cfg, nil
}

func mergeFileConfig(dst *Config, src Config) {
	overlayString(&dst.Model, src.Model)
	overlayString(&dst.OllamaURL, src.OllamaURL)
	overlayString(&dst.NumCtx, src.NumCtx)
	overlayString(&dst.KeepAlive, src.KeepAlive)
	overlayString(&dst.ReasoningEffort, src.ReasoningEffort)
	overlayString(&dst.ExtractReasoningEffort, src.ExtractReasoningEffort)
	overlayString(&dst.DocsDir, src.DocsDir)
	overlayString(&dst.Language, src.Language)
	dst.Ignore = src.Ignore
	dst.Sampling = src.Sampling
	dst.ExtraInstructions = strings.TrimSpace(src.ExtraInstructions)
	dst.Prompts = src.Prompts
}

func applyEnv(cfg *Config) {
	overlayString(&cfg.Model, os.Getenv(EnvModel))
	overlayString(&cfg.OllamaURL, os.Getenv(EnvOllamaHost))
	overlayString(&cfg.OllamaURL, os.Getenv(EnvOllamaURL))
	overlayString(&cfg.NumCtx, os.Getenv(EnvNumCtx))
	overlayString(&cfg.KeepAlive, os.Getenv(EnvKeepAlive))
	overlayString(&cfg.ReasoningEffort, os.Getenv(EnvReasoningEffort))
	overlayString(&cfg.ExtractReasoningEffort, os.Getenv(EnvExtractReasoningEffort))
	overlayString(&cfg.DocsDir, os.Getenv(EnvDocsDir))
	overlayString(&cfg.Language, os.Getenv(EnvLanguage))
}

func applyFlags(cfg *Config, flags CLIFlags) {
	overlayString(&cfg.Model, flags.Model)
	overlayString(&cfg.OllamaURL, flags.OllamaURL)
	overlayString(&cfg.NumCtx, flags.NumCtx)
	overlayString(&cfg.KeepAlive, flags.KeepAlive)
	overlayString(&cfg.ReasoningEffort, flags.ReasoningEffort)
	overlayString(&cfg.ExtractReasoningEffort, flags.ExtractReasoningEffort)
	overlayString(&cfg.DocsDir, flags.DocsDir)
	overlayString(&cfg.Language, flags.Language)
}

func overlayString(dst *string, val string) {
	if trimmed := strings.TrimSpace(val); trimmed != "" {
		*dst = trimmed
	}
}

func normalizeOllamaURL(raw string) string {
	s := strings.TrimRight(strings.TrimSpace(raw), "/")
	if s == "" {
		return DefaultOllamaURL
	}
	if strings.Contains(s, "://") {
		return s
	}
	if strings.HasPrefix(s, ":") {
		return "http://localhost" + s
	}
	if loopback, ok := prependLoopbackScheme(s); ok {
		return loopback
	}
	return "https://" + s
}

func prependLoopbackScheme(s string) (string, bool) {
	if rest, ok := cutHostPrefix(s, "localhost"); ok {
		return "http://localhost" + rest, true
	}
	if rest, ok := cutHostPrefix(s, "127.0.0.1"); ok {
		return "http://127.0.0.1" + rest, true
	}
	if rest, ok := cutHostPrefix(s, "[::1]"); ok {
		return "http://[::1]" + rest, true
	}
	return "", false
}

func cutHostPrefix(s, host string) (string, bool) {
	rest, ok := strings.CutPrefix(s, host)
	if !ok {
		return "", false
	}
	if rest == "" || rest[0] == ':' || rest[0] == '/' {
		return rest, true
	}
	return "", false
}

func normalizeNumCtx(raw string) (string, error) {
	norm := strings.TrimSpace(strings.ToLower(raw))
	if norm == "auto" || norm == "max" {
		return norm, nil
	}
	n, err := strconv.Atoi(norm)
	if err != nil || n <= 0 {
		return "", fmt.Errorf("invalid num_ctx %q: must be \"auto\", \"max\", or a positive integer", raw)
	}
	return strconv.Itoa(n), nil
}

func deduplicate(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	result := make([]string, 0, len(items))
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if _, exists := seen[trimmed]; !exists {
			seen[trimmed] = struct{}{}
			result = append(result, trimmed)
		}
	}
	return result
}
