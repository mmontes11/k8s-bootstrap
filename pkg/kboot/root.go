// Package kboot builds the kboot command tree: the commands of the Kubernetes
// bootstrap toolkit and the flags they bind.
package kboot

import (
	"github.com/spf13/cobra"
)

// The values of the persistent flags: they are bound once, when the root
// command is built, and read through these references by the commands and the
// logger, so a flag name is written in a single place.
var (
	logLevel string
	dryRun   bool
)

// NewRootCmd builds the kboot command tree.
func NewRootCmd() *cobra.Command {
	rootCmd := &cobra.Command{
		Use:          "kboot",
		Short:        "Kubernetes bootstrap toolkit",
		SilenceUsage: true,
		// The CLI reference under docs/cli-reference is generated from the command
		// tree and checked against the committed one in CI: without this, the
		// generation date would make every run differ.
		DisableAutoGenTag: true,
	}
	rootCmd.AddCommand(newJoinCmd())
	// The CLI reference includes the completion command, which Cobra adds when
	// the CLI executes: add it here so the docs generator — which builds the
	// tree without executing — sees the same tree the user gets.
	rootCmd.InitDefaultCompletionCmd()
	rootCmd.PersistentFlags().StringVar(&logLevel, "log-level", "info",
		"Log level of the timestamped stdout logs: debug, info, warn or error")
	rootCmd.PersistentFlags().BoolVar(&dryRun, "dry-run", false,
		"Generate the configuration files as usual without copying them to the target node or mutating the cluster")
	return rootCmd
}
