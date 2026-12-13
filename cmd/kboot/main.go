// kboot is the Kubernetes bootstrap toolkit: a single CLI gluing the commands
// this repository provides.
package main

import (
	"os"

	"github.com/spf13/cobra"
)

// The values of the persistent flags: they are bound once, when the root
// command is built, and read through these references by the commands and the
// logger, so a flag name is written in a single place.
var (
	logLevel string
	dryRun   bool
)

var rootCmd = &cobra.Command{
	Use:          "kboot",
	Short:        "Kubernetes bootstrap toolkit",
	SilenceUsage: true,
	// The CLI reference under docs/cli-reference is generated from the command
	// tree and checked against the committed one in CI: without this, the
	// generation date would make every run differ.
	DisableAutoGenTag: true,
}

func main() {
	rootCmd.AddCommand(newJoinCmd())
	rootCmd.AddCommand(newDocsCmd(rootCmd))
	rootCmd.PersistentFlags().StringVar(&logLevel, "log-level", "info",
		"Log level of the timestamped stdout logs: debug, info, warn or error")
	rootCmd.PersistentFlags().BoolVar(&dryRun, "dry-run", false,
		"Generate the configuration files as usual without copying them to the target node or mutating the cluster")
	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}
