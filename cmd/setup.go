package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/arrase/code-reducer/internal/config"
	"github.com/arrase/code-reducer/internal/ollama"
)

var setupCmd = &cobra.Command{
	Use:   "setup",
	Short: "Interactively configure .code-reducer.yaml",
	Long:  `List local Ollama models, inspect the selected model's capabilities and context window, and save a minimal .code-reducer.yaml.`,
	RunE: func(cmd *cobra.Command, _ []string) error {
		repoRoot, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("get working directory: %w", err)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		return RunSetupFlow(ctx, repoRoot, cmd.InOrStdin(), cmd.OutOrStdout())
	},
}

func init() {
	RootCmd.AddCommand(setupCmd)
}

// RunSetupFlow runs the interactive configuration wizard and saves a minimal .code-reducer.yaml.
func RunSetupFlow(ctx context.Context, repoRoot string, in io.Reader, out io.Writer) error {
	reader := bufio.NewReader(in)
	fmt.Fprintln(out, "Code-Reducer Setup")
	fmt.Fprintln(out, "------------------")

	current := loadInitialSetupConfig(repoRoot)

	ollamaURL, err := promptString(reader, out, "Ollama URL", current.OllamaURL)
	if err != nil {
		return fmt.Errorf("read Ollama URL: %w", err)
	}
	ollamaURL = normalizeSetupOllamaURL(ollamaURL)

	chosenModel, err := selectSetupModel(ctx, reader, out, ollamaURL, current.Model)
	if err != nil {
		return err
	}
	inspectSetupModel(ctx, out, ollamaURL, chosenModel, current.Sampling)

	saveCfg, err := promptSetupConfig(reader, out, current, ollamaURL, chosenModel)
	if err != nil {
		return err
	}
	if err := config.Save(repoRoot, saveCfg); err != nil {
		return fmt.Errorf("save %s: %w", config.ConfigFileName, err)
	}
	fmt.Fprintf(out, "Saved minimal configuration to %s\n", config.ConfigFileName)
	return nil
}

func normalizeSetupOllamaURL(raw string) string {
	s := strings.TrimRight(strings.TrimSpace(raw), "/")
	if s == "" {
		return config.DefaultOllamaURL
	}
	if strings.Contains(s, "://") {
		return s
	}
	if strings.HasPrefix(s, ":") {
		return "http://localhost" + s
	}
	if rest, ok := cutLoopbackPrefix(s, "localhost"); ok {
		return "http://localhost" + rest
	}
	if rest, ok := cutLoopbackPrefix(s, "127.0.0.1"); ok {
		return "http://127.0.0.1" + rest
	}
	if rest, ok := cutLoopbackPrefix(s, "[::1]"); ok {
		return "http://[::1]" + rest
	}
	return "https://" + s
}

func cutLoopbackPrefix(s, host string) (string, bool) {
	rest, ok := strings.CutPrefix(s, host)
	if !ok {
		return "", false
	}
	return rest, rest == "" || rest[0] == ':' || rest[0] == '/'
}

func selectSetupModel(ctx context.Context, reader *bufio.Reader, out io.Writer, ollamaURL, currentModel string) (string, error) {
	models, listErr := ollama.ListModels(ctx, ollamaURL)
	if listErr != nil {
		fmt.Fprintf(out, "Note: could not list models from %s (%v)\n", ollamaURL, listErr)
	} else if len(models) > 0 {
		fmt.Fprintln(out, "Available Ollama models:")
		for i, m := range models {
			fmt.Fprintf(out, "  [%d] %s%s\n", i+1, m.Name, formatModelDetails(m))
		}
	}

	defaultModel := currentModel
	modelPrompt := "Model name"
	if len(models) > 0 {
		modelPrompt = "Model name or number"
		if defaultModel == "" {
			defaultModel = models[0].Name
		}
	}

	modelInput, err := promptString(reader, out, modelPrompt, defaultModel)
	if err != nil {
		return "", fmt.Errorf("read model name: %w", err)
	}
	chosenModel := resolveModelChoice(modelInput, models)
	if chosenModel == "" {
		return "", fmt.Errorf("model name cannot be empty")
	}
	return chosenModel, nil
}

func inspectSetupModel(ctx context.Context, out io.Writer, ollamaURL, chosenModel string, sampling ollama.SamplingParams) {
	profile, err := ollama.Inspect(ctx, ollamaURL, chosenModel, "auto", sampling)
	if err != nil {
		fmt.Fprintf(out, "Note: could not inspect %q (%v)\n", chosenModel, err)
		return
	}
	fmt.Fprintf(out, "Profile: %s\n", profile.Summary())
	if profile.Thinking == nil {
		return
	}
	vals := make([]string, len(profile.Thinking.Values))
	for i := range profile.Thinking.Values {
		vals[i] = profile.Thinking.Values[i].String()
	}
	fmt.Fprintf(out, "Thinking: values=[%s] default=%s\n", strings.Join(vals, ", "), profile.Thinking.Default.String())
}

func promptSetupConfig(reader *bufio.Reader, out io.Writer, current config.Config, ollamaURL, chosenModel string) (config.Config, error) {
	numCtx, err := promptString(reader, out, "Context window (auto, max, or integer)", current.NumCtx)
	if err != nil {
		return config.Config{}, fmt.Errorf("read num_ctx: %w", err)
	}
	reasoningEffort, err := promptString(reader, out, "Synthesis reasoning effort (off, low, medium, high, default)", current.ReasoningEffort)
	if err != nil {
		return config.Config{}, fmt.Errorf("read reasoning_effort: %w", err)
	}
	extractEffort, err := promptString(reader, out, "Extraction reasoning effort (off, low, default)", current.ExtractReasoningEffort)
	if err != nil {
		return config.Config{}, fmt.Errorf("read extract_reasoning_effort: %w", err)
	}
	docsDir, err := promptString(reader, out, "Documentation directory", current.DocsDir)
	if err != nil {
		return config.Config{}, fmt.Errorf("read docs_dir: %w", err)
	}
	language, err := promptString(reader, out, "Documentation language", current.Language)
	if err != nil {
		return config.Config{}, fmt.Errorf("read language: %w", err)
	}
	ignores, err := promptStringList(reader, out, "Extra ignore patterns (comma-separated, 'clear' to empty)", current.Ignore)
	if err != nil {
		return config.Config{}, fmt.Errorf("read ignore patterns: %w", err)
	}

	saveCfg := config.Config{
		Model:                  chosenModel,
		NumCtx:                 numCtx,
		ReasoningEffort:        reasoningEffort,
		ExtractReasoningEffort: extractEffort,
		DocsDir:                docsDir,
		Language:               language,
		Ignore:                 ignores,
		Sampling:               current.Sampling,
		ExtraInstructions:      current.ExtraInstructions,
		Prompts:                current.Prompts,
	}
	if ollamaURL != config.DefaultOllamaURL {
		saveCfg.OllamaURL = ollamaURL
	}
	if current.KeepAlive != "" && current.KeepAlive != config.DefaultKeepAlive {
		saveCfg.KeepAlive = current.KeepAlive
	}
	return saveCfg, nil
}

func loadInitialSetupConfig(repoRoot string) config.Config {
	cfg, err := config.Resolve(repoRoot, cliFlags(""))
	if err != nil {
		return config.Default()
	}
	return cfg
}

func resolveModelChoice(input string, models []ollama.ModelSummary) string {
	trimmed := strings.TrimSpace(input)
	if idx, err := strconv.Atoi(trimmed); err == nil && idx >= 1 && idx <= len(models) {
		return models[idx-1].Name
	}
	return trimmed
}

func formatModelDetails(m ollama.ModelSummary) string {
	var parts []string
	if m.Details.ParameterSize != "" {
		parts = append(parts, m.Details.ParameterSize)
	}
	if m.Details.QuantizationLevel != "" {
		parts = append(parts, m.Details.QuantizationLevel)
	}
	if m.Size > 0 {
		parts = append(parts, formatBytes(m.Size))
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

func promptString(reader *bufio.Reader, out io.Writer, promptMsg, defaultVal string) (string, error) {
	if defaultVal == "" {
		fmt.Fprintf(out, "%s: ", promptMsg)
	} else {
		fmt.Fprintf(out, "%s [%s]: ", promptMsg, defaultVal)
	}
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if errors.Is(err, io.EOF) && line == "" {
		return defaultVal, nil
	}
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return defaultVal, nil
	}
	return trimmed, nil
}

func promptStringList(reader *bufio.Reader, out io.Writer, promptMsg string, existing []string) ([]string, error) {
	raw, err := promptString(reader, out, promptMsg, strings.Join(existing, ", "))
	if err != nil {
		return nil, err
	}
	lower := strings.ToLower(strings.TrimSpace(raw))
	if lower == "" || lower == "clear" || lower == "none" {
		return nil, nil
	}
	var outList []string
	for part := range strings.SplitSeq(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			outList = append(outList, trimmed)
		}
	}
	return outList, nil
}

func formatBytes(n int64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case n >= gb:
		return fmt.Sprintf("%.1f GB", float64(n)/float64(gb))
	case n >= mb:
		return fmt.Sprintf("%.1f MB", float64(n)/float64(mb))
	case n >= kb:
		return fmt.Sprintf("%.1f KB", float64(n)/float64(kb))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
