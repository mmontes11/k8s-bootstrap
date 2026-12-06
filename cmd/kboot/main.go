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
	rootCmd.AddCommand(newKubeadmConfigCmd(), newTalosConfigCmd())
	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}
