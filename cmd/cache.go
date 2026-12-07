package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/spf13/cobra"

	"github.com/arrase/code-reducer/internal/cache"
	"github.com/arrase/code-reducer/internal/security"
)

var cacheCmd = &cobra.Command{
	Use:   "cache",
	Short: "Inspect or clean the content-addressed LLM artifact cache",
}

var cacheStatsCmd = &cobra.Command{
	Use:   "stats",
	Short: "Show disk cache entry counts and total size",
	RunE: func(cmd *cobra.Command, _ []string) error {
		repoRoot, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("get working directory: %w", err)
		}

		out := cmd.OutOrStdout()
		cacheDir := filepath.Join(repoRoot, security.StateDirName, "cache")
		if _, err := os.Stat(cacheDir); errors.Is(err, os.ErrNotExist) {
			fmt.Fprintln(out, "Cache is empty (0 entries, 0 B).")
			return nil
		}

		store, err := cache.Open(repoRoot)
		if err != nil {
			return err
		}
		stats, err := store.Stats()
		if err != nil {
			return err
		}

		fmt.Fprintf(out, "Cache directory: %s\n", store.Dir())
		fmt.Fprintf(out, "Entries: %d (%s)\n", stats.Entries, formatBytes(stats.TotalBytes))
		if len(stats.ByKind) > 0 {
			kinds := make([]string, 0, len(stats.ByKind))
			for k := range stats.ByKind {
				kinds = append(kinds, k)
			}
			sort.Strings(kinds)
			for _, k := range kinds {
				fmt.Fprintf(out, "  %-14s %d\n", k+":", stats.ByKind[k])
			}
		}
		return nil
	},
}

var cacheCleanCmd = &cobra.Command{
	Use:   "clean",
	Short: "Remove all entries from the disk cache",
	RunE: func(cmd *cobra.Command, _ []string) error {
		repoRoot, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("get working directory: %w", err)
		}

		out := cmd.OutOrStdout()
		cacheDir := filepath.Join(repoRoot, security.StateDirName, "cache")
		if _, err := os.Stat(cacheDir); errors.Is(err, os.ErrNotExist) {
			fmt.Fprintln(out, "Cache is already empty (removed 0 entries).")
			return nil
		}

		store, err := cache.Open(repoRoot)
		if err != nil {
			return err
		}
		removed, err := store.Clean()
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Removed %d cached entries.\n", removed)
		return nil
	},
}

func init() {
	cacheCmd.AddCommand(cacheStatsCmd)
	cacheCmd.AddCommand(cacheCleanCmd)
	RootCmd.AddCommand(cacheCmd)
}
