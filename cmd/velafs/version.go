package main

import (
	"fmt"
	"runtime"
	"runtime/debug"

	"github.com/spf13/cobra"
)

// version returns the version of this binary as the Go toolchain recorded
// it: the tag for a build of a tagged commit, a pseudo-version with the
// commit otherwise, or "dev" when none was recorded, as under go run.
func version() string {
	info, _ := debug.ReadBuildInfo() // nil if there is none
	return versionOf(info)
}

// versionOf returns the version in info, which may be nil.
func versionOf(info *debug.BuildInfo) string {
	if info == nil || info.Main.Version == "" || info.Main.Version == "(devel)" {
		return "dev"
	}
	return info.Main.Version
}

// userAgent identifies velafs and its version to the Vela server.
func userAgent() string { return "velafs/" + version() }

// versionLine is what "velafs version" and "velafs --version" print.
func versionLine() string {
	return fmt.Sprintf("velafs %s (%s, %s/%s)\n", version(), runtime.Version(), runtime.GOOS, runtime.GOARCH)
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprint(cmd.OutOrStdout(), versionLine())
			return err
		},
	}
}
