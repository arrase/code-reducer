package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/arrase/code-reducer/internal/config"
)

var (
	modelFlag     string
	ollamaURLFlag string
	numCtxFlag    string
	effortFlag    string
	docsDirFlag   string
	languageFlag  string
)

var RootCmd = &cobra.Command{
	Use:               "code-reducer",
	Short:             "Generate and query grounded architecture and module documentation using local Ollama models.",
	CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
	SilenceUsage:      true,
	SilenceErrors:     true,
}

func init() {
	pf := RootCmd.PersistentFlags()
	pf.StringVar(&modelFlag, "model", "", "Ollama model name (e.g. qwen4:35b-a3b)")
	pf.StringVar(&ollamaURLFlag, "ollama-url", "", "Ollama server URL (default http://localhost:11434)")
	pf.StringVar(&numCtxFlag, "num-ctx", "", "Ollama context window size (auto, max, or positive integer)")
	pf.StringVar(&effortFlag, "effort", "", "Synthesis reasoning effort (off, low, medium, high, default)")
	pf.StringVar(&docsDirFlag, "docs-dir", "", "Output directory for generated markdown docs")
	pf.StringVar(&languageFlag, "language", "", "Target language for generated documentation")
}

func cliFlags(extractEffort string) config.CLIFlags {
	return config.CLIFlags{
		Model:                  modelFlag,
		OllamaURL:              ollamaURLFlag,
		NumCtx:                 numCtxFlag,
		ReasoningEffort:        effortFlag,
		ExtractReasoningEffort: extractEffort,
		DocsDir:                docsDirFlag,
		Language:               languageFlag,
	}
}

func resolveCurrentConfig(extractEffort string) (string, config.Config, error) {
	repoRoot, err := os.Getwd()
	if err != nil {
		return "", config.Config{}, fmt.Errorf("get working directory: %w", err)
	}
	cfg, err := config.Resolve(repoRoot, cliFlags(extractEffort))
	if err != nil {
		return "", config.Config{}, err
	}
	return repoRoot, cfg, nil
}
