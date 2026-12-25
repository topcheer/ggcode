package main

import (
	"os"

	"github.com/spf13/cobra"
	"github.com/topcheer/ggcode/internal/screencap"
)

// newScreenCaptureHelperCmd is the hidden subcommand the seat's copy of
// itself runs as: ScreenCaptureKit served over stdin/stdout in a recyclable
// process (internal/screencap). No config, no TUI, no logging setup - the
// seat only ever starts it with pipes.
func newScreenCaptureHelperCmd() *cobra.Command {
	return &cobra.Command{
		Use:    screencap.HelperSubcommand,
		Short:  "Internal: ScreenCaptureKit in a recyclable helper process (hidden)",
		Hidden: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return screencap.Serve(os.Stdin, os.Stdout)
		},
	}
}
