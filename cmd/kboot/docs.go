// The docs command generates the CLI reference — one markdown file per command
// — from the command tree into docs/cli-reference: the `make docs-cli` target
// runs it and the README links to the result. It is hidden: the reference
// documents the user-facing commands, not the generator.
package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"github.com/spf13/cobra/doc"
)

// docsFlags holds the values of the docs flags, bound once when the command is
// built and read through the references the run function receives.
type docsFlags struct {
	outputDir string
}

func newDocsCmd(root *cobra.Command) *cobra.Command {
	var flags docsFlags
	cmd := &cobra.Command{
		Use:    "docs",
		Short:  "Generate the CLI reference documentation",
		Hidden: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDocs(root, &flags)
		},
	}
	cmd.Flags().StringVar(&flags.outputDir, "output-dir", "docs/cli-reference",
		"Directory the CLI reference markdown files are generated into")
	return cmd
}

func runDocs(root *cobra.Command, flags *docsFlags) error {
	if err := os.MkdirAll(flags.outputDir, 0o755); err != nil {
		return fmt.Errorf("error creating %s: %w", flags.outputDir, err)
	}
	if err := doc.GenMarkdownTree(root, flags.outputDir); err != nil {
		return fmt.Errorf("error generating the CLI reference: %w", err)
	}
	return nil
}
