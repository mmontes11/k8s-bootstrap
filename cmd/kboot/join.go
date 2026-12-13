package kboot

import (
	"github.com/spf13/cobra"
)

// newJoinCmd builds the join command, the parent of the per-cluster-type join
// subcommands.
func newJoinCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "join",
		Short: "Join a node to a cluster",
	}
	cmd.AddCommand(newJoinKubeadmCmd(), newJoinTalosCmd())
	return cmd
}
