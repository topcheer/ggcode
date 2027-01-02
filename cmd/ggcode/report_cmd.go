package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/spf13/cobra"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/restart"
	"github.com/topcheer/ggcode/internal/safego"
)

func newReportCmd() *cobra.Command {
	var (
		output      string
		noOpen      bool
		sessionsDir string
	)
	cmd := &cobra.Command{
		Use:   "report",
		Short: "Generate a session analytics HTML report",
		Long: `Scans all session JSONL files and generates a self-contained HTML report
with token usage trends, per-session details, TTFT analysis, and tool statistics.

Charts are fully offline (Chart.js embedded in the binary).`,
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := sessionsDir
			if dir == "" {
				var err error
				dir, err = findSessionsDir()
				if err != nil {
					return fmt.Errorf("cannot find sessions directory: %w\nIf your sessions are elsewhere, use --sessions-dir flag", err)
				}
			}

			fmt.Fprintf(os.Stderr, "ggcode report: scanning %s ...\n", dir)
			results, err := scanAllSessions(dir)
			if err != nil {
				return fmt.Errorf("scan failed: %w", err)
			}
			if len(results) == 0 {
				return fmt.Errorf("no sessions found in %s", dir)
			}

			report := buildReport(results)
			html, err := generateHTML(report)
			if err != nil {
				return fmt.Errorf("generate HTML: %w", err)
			}

			outPath := output
			if err := os.WriteFile(outPath, []byte(html), 0644); err != nil {
				return fmt.Errorf("write %s: %w", outPath, err)
			}

			sizeStr := "bytes"
			size := int64(len(html))
			if size >= 1_000_000_000 {
				sizeStr = fmt.Sprintf("%.1f GB", float64(size)/1_000_000_000)
			} else if size >= 1_000_000 {
				sizeStr = fmt.Sprintf("%.1f MB", float64(size)/1_000_000)
			} else if size >= 1_000 {
				sizeStr = fmt.Sprintf("%.1f KB", float64(size)/1_000)
			}
			fmt.Fprintf(os.Stderr, "ggcode report: wrote %s (%s, %d sessions)\n", outPath, sizeStr, len(report.Sessions))

			if !noOpen {
				openBrowserOut(outPath)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "ggreport.html", "output HTML file path")
	cmd.Flags().BoolVar(&noOpen, "no-open", false, "do not auto-open the report in browser")
	cmd.Flags().StringVar(&sessionsDir, "sessions-dir", "", "override sessions directory (default: ~/.ggcode/sessions)")
	return cmd
}

func openBrowserOut(path string) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return
	}
	url := "file://" + abs
	var c *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		c = exec.Command("open", url)
	case "linux":
		c = exec.Command("xdg-open", url)
	case "windows":

		c = exec.Command("cmd", "/c", "start", "", url)
	default:
		return
	}
	startBrowserLauncher(c)
}

// waitBrowserLauncher reaps the browser launcher off the caller's goroutine. A
// variable so the regression test can observe that the reap happens.
var waitBrowserLauncher = func(c *restart.Child) { _ = c.Wait() }

// startBrowserLauncher runs the platform launcher (`open`, `xdg-open`,
// `cmd /c start`) and reaps it in the background: the launcher exits as soon as
// it has handed the URL to the browser, but without a Wait every call left a
// zombie behind for the life of the process.
func startBrowserLauncher(c *exec.Cmd) error {
	if c == nil {
		return nil
	}
	if err := c.Start(); err != nil {
		debug.Log("cmd", "open browser: %v", err)
		return err
	}
	// #6396 follow-up: tracked so an in-place restart (syscall.Exec keeps the
	// pid) reaps a launcher still in flight before the exec instead of handing
	// its zombie to the new image; this reap and the restart path share the
	// single-flight Wait.
	child := restart.Track("cmd.browserLauncher", c, nil)
	safego.Go("cmd.browserLauncher", func() { waitBrowserLauncher(child) })
	return nil
}
