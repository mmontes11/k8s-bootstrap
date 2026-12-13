// The gen_cli_reference program generates the CLI reference — one markdown file
// per command — from the kboot command tree into docs/cli-reference: the
// `make docs-cli` target runs it and the CI checks the generated files against
// the committed ones.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/spf13/cobra/doc"

	"github.com/mmontes11/k8s-bootstrap/pkg/kboot"
)

func main() {
	outputDir := flag.String("output-dir", "docs/cli-reference",
		"Directory the CLI reference markdown files are generated into")
	flag.Parse()

	if err := run(*outputDir); err != nil {
		log.Fatal(err)
	}
}

func run(outputDir string) error {
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return fmt.Errorf("error creating %s: %w", outputDir, err)
	}
	if err := doc.GenMarkdownTree(kboot.NewRootCmd(), outputDir); err != nil {
		return fmt.Errorf("error generating the CLI reference: %w", err)
	}
	return nil
}
