package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/arrase/code-reducer/internal/search"
	"github.com/arrase/code-reducer/internal/tools"
)

var readSectionFlag string

var readCmd = &cobra.Command{
	Use:   "read <doc_path>",
	Short: "Read a full documentation page or a specific heading section",
	Long:  `Read a markdown page or heading section from the generated wiki (e.g., 'architecture.md', 'modules/internal/pipeline.md#public-api', or 'modules/cmd.md -s "Component Roles"').`,
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		repoRoot, cfg, err := resolveCurrentConfig("")
		if err != nil {
			return err
		}

		target := args[0]
		if section := strings.TrimSpace(readSectionFlag); section != "" && !strings.Contains(target, "#") {
			anchor := tools.SlugifyHeading(strings.TrimPrefix(section, "#"))
			if anchor != "" {
				target += "#" + anchor
			}
		}

		content, err := search.ReadWikiSection(repoRoot, cfg.DocsDir, target)
		if err != nil {
			return err
		}

		out := cmd.OutOrStdout()
		if strings.HasSuffix(content, "\n") {
			fmt.Fprint(out, content)
		} else {
			fmt.Fprintln(out, content)
		}
		return nil
	},
}

func init() {
	readCmd.Flags().StringVarP(&readSectionFlag, "section", "s", "", "Heading title or anchor slug to extract from the document")
	RootCmd.AddCommand(readCmd)
}
