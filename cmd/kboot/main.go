// kboot is the Kubernetes bootstrap toolkit: a single CLI gluing the commands
// this repository provides.
package main

import (
	"os"

	"github.com/mmontes11/k8s-bootstrap/cmd"
)

func main() {
	if err := cmd.NewRootCmd().Execute(); err != nil {
		os.Exit(1)
	}
}
