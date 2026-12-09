package main

import (
	"fmt"
	"io"
	"runtime"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

type versionInfo struct {
	Version   string `json:"version"`
	GoVersion string `json:"go_version"`
	Root      string `json:"root"`
}

func newVersionCmd(out *cli.Output) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print Saasyville's version and the config root",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := config.Root()
			if err != nil {
				return err
			}
			info := versionInfo{Version: version, GoVersion: runtime.Version(), Root: root}
			return out.Emit(info, func(w io.Writer) {
				c := out.Color
				fmt.Fprintf(w, "Saasyville %s %s\n%s %s\n", c.Bold(info.Version), c.Dim("("+info.GoVersion+")"), c.Dim("config root:"), info.Root)
			})
		},
	}
}
