package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"github.com/arrase/code-reducer/internal/config"
	"github.com/arrase/code-reducer/internal/pipeline"
	"github.com/arrase/code-reducer/internal/tools"
)

var (
	generateForceFlag         bool
	generateExtractEffortFlag string
)

var generateCmd = &cobra.Command{
	Use:   "generate",
	Short: "Generate or incrementally update repository documentation",
	Long:  `Run deterministic static analysis and staged LLM synthesis to generate or update the project wiki idempotently.`,
	RunE: func(cmd *cobra.Command, _ []string) error {
		repoRoot, cfg, err := resolveCurrentConfig(generateExtractEffortFlag)
		if err != nil {
			return err
		}
		if err := tools.VerifyGitRepo(repoRoot); err != nil {
			return err
		}

		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		if cfg.Model == "" {
			if !config.Exists(repoRoot) && isInteractiveStdin() {
				if err := RunSetupFlow(ctx, repoRoot, cmd.InOrStdin(), cmd.OutOrStdout()); err != nil {
					return err
				}
				cfg, err = config.Resolve(repoRoot, cliFlags(generateExtractEffortFlag))
				if err != nil {
					return err
				}
			}
			if cfg.Model == "" {
				return fmt.Errorf("no model configured; run 'code-reducer setup' or pass --model")
			}
		}

		out := cmd.OutOrStdout()
		res, err := pipeline.Run(ctx, pipeline.RunOptions{
			RepoRoot: repoRoot,
			Config:   cfg,
			Force:    generateForceFlag,
			Out:      out,
		})
		if err != nil {
			return err
		}

		printGenerateSummary(out, res)
		return nil
	},
}

func init() {
	generateCmd.Flags().BoolVar(&generateForceFlag, "force", false, "Bypass disk cache reads and regenerate all LLM artifacts")
	generateCmd.Flags().StringVar(&generateExtractEffortFlag, "extract-effort", "", "Reasoning effort for Stage 1 file extraction (off, low, default)")
	RootCmd.AddCommand(generateCmd)
}

func isInteractiveStdin() bool {
	fd := os.Stdin.Fd()
	return isatty.IsTerminal(fd) || isatty.IsCygwinTerminal(fd)
}

func printGenerateSummary(out io.Writer, res *pipeline.RunResult) {
	prunedNote := ""
	if len(res.PrunedDocs) > 0 {
		prunedNote = fmt.Sprintf(", pruned %d stale file(s)", len(res.PrunedDocs))
	}
	fmt.Fprintf(out, "Done: wrote %d doc(s)%s\n", len(res.WrittenDocs), prunedNote)
	fmt.Fprintf(out, "Disk cache: file=%d/%d hits | module=%d/%d hits | global=%d/%d hits\n",
		res.FileCache.Hits, res.FileCache.Hits+res.FileCache.Misses,
		res.ModuleCache.Hits, res.ModuleCache.Hits+res.ModuleCache.Misses,
		res.GlobalCache.Hits, res.GlobalCache.Hits+res.GlobalCache.Misses,
	)
	fmt.Fprintf(out, "Ollama: %s\n", res.OllamaStats.Summary())
}
