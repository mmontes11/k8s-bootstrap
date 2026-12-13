// kboot is the Kubernetes bootstrap toolkit: a single CLI gluing the commands
// this repository provides.
package main

import (
	"os"

	"github.com/mmontes11/k8s-bootstrap/pkg/kboot"
)

func main() {
	if err := kboot.NewRootCmd().Execute(); err != nil {
		os.Exit(1)
	}
}
