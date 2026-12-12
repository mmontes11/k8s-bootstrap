// kboot is the Kubernetes bootstrap toolkit: a single CLI gluing the commands
// this repository provides.
package main

import (
	"os"

	"github.com/spf13/cobra"
)

var rootCmd = &cobra.Command{
	Use:          "kboot",
	Short:        "Kubernetes bootstrap toolkit",
	SilenceUsage: true,
}

func main() {
	rootCmd.AddCommand(newJoinCmd())
	rootCmd.PersistentFlags().String("log-level", "info",
		"Log level of the timestamped stdout logs: debug, info, warn or error")
	rootCmd.PersistentFlags().Bool("dry-run", false,
		"Generate the configuration files as usual without copying them to the target node or mutating the cluster")
	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}
