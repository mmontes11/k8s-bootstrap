// The docs program generates the CLI reference — one markdown file per command —
// from the kboot command tree into docs/cli-reference: the `make docs-cli`
// target runs it and the CI checks the generated files against the committed
// ones.
package main

import (
	"log"

	"github.com/spf13/cobra/doc"

	"github.com/mmontes11/k8s-bootstrap/cmd/kboot"
)

func main() {
	root := kboot.NewRootCmd()
	// The CLI reference is committed and checked in CI: without this, the
	// generation date would make every run differ.
	root.DisableAutoGenTag = true

	if err := doc.GenMarkdownTree(root, "docs/cli-reference"); err != nil {
		log.Fatal(err)
	}
}
