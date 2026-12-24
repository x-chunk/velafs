// Command velafs mounts a Vela file store as a local filesystem using FUSE.
//
// velafs is a Research Preview; see README.md.
package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

func main() {
	if err := newRootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "velafs:", err)
		os.Exit(1)
	}
}

// newRootCmd returns the velafs command tree.
func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "velafs",
		Short:         "Mount a Vela file store with FUSE (Research Preview)",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       version(), // enables --version
	}
	root.SetVersionTemplate(versionLine())
	root.AddCommand(newMountCmd(), newVersionCmd())
	return root
}
