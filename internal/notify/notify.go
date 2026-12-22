package notify

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
)

// Emitter is where a notification is delivered: Bell rings the terminal bell,
// Desktop posts an OS notification. The default emitter writes BEL to stdout
// and runs the desktop notifier on its own goroutine; tests substitute a
// recorder so the mode / min_duration policy below is verifiable without a
// terminal (tui2 notifications, tui2-retirement PR-N).
type Emitter interface {
	Bell()
	Desktop(title, body string)
}

// Notifier applies the notifications config (mode, min_duration, bell,
// desktop) to an Emitter. The config is read on every call, so /notify changes
// apply to the next event without a restart.
type Notifier struct {
	em Emitter
}

// New wraps an emitter; nil selects the default one (stdout bell, OS desktop
// notifier).
func New(em Emitter) *Notifier {
	if em == nil {
		em = stdEmitter{}
	}
	return &Notifier{em: em}
}

var defaultNotifier = New(nil)

// OnCompletion is the legacy TUI's completion entry point on the default
// emitter: bell and/or desktop notification per notifications.mode, only for
// runs that lasted at least min_duration in "long" mode, on success and
// failure alike.
func OnCompletion(cfg config.NotificationConfig, duration time.Duration, failed bool, summary string) {
	defaultNotifier.OnCompletion(cfg, duration, failed, summary)
}

// OnInputNeeded is the legacy TUI's "input needed" entry point on the default
// emitter (anything but mode "off" notifies).
func OnInputNeeded(cfg config.NotificationConfig, summary string) {
	defaultNotifier.OnInputNeeded(cfg, summary)
}

// OnCompletion rings for a finished run: "off" never, "errors" only for
// failures, "long" for successful runs that lasted at least min_duration
// (whole seconds, as the legacy TUI compares) and for every failure, "all"
// always.
func (n *Notifier) OnCompletion(cfg config.NotificationConfig, duration time.Duration, failed bool, summary string) {
	mode := cfg.EffectiveMode()

	switch mode {
	case "off":
		return
	case "errors":
		if !failed {
			return
		}
	case "long":
		if failed {
			break
		}
		if int(duration.Seconds()) < cfg.EffectiveMinDuration() {
			return
		}
	case "all":
	}

	if cfg.ShouldBell() {
		n.em.Bell()
	}
	if cfg.Desktop {
		title := "ggcode: task complete"
		body := summary
		if failed {
			title = "ggcode: task failed"
			if body == "" {
				body = "The agent run ended with an error."
			}
		}
		n.em.Desktop(title, body)
	}
}

// OnInputNeeded rings while the agent is blocked on the user (approval, diff
// confirmation, question); only mode "off" silences it.
func (n *Notifier) OnInputNeeded(cfg config.NotificationConfig, summary string) {
	if cfg.EffectiveMode() == "off" {
		return
	}
	if cfg.ShouldBell() {
		n.em.Bell()
	}
	if cfg.Desktop {
		title := "ggcode: input needed"
		body := summary
		if body == "" {
			body = "The agent is waiting for your response."
		}
		n.em.Desktop(title, body)
	}
}

// stdEmitter is the production emitter.
type stdEmitter struct{}

// Bell writes BEL to stdout, the way the legacy TUI always did.
func (stdEmitter) Bell() {
	fmt.Print("\x07")
}

// Desktop runs the OS notifier off the caller's thread; a failure only reaches
// the debug log.
func (stdEmitter) Desktop(title, body string) {
	safego.Go("notify.desktop", func() {
		fireDesktop(title, body)
	})
}

func appleScriptEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `"`, `\"`)
}

func fireDesktop(title, body string) {
	var cmd *exec.Cmd

	switch runtime.GOOS {
	case "darwin":
		asTitle := appleScriptEscape(title)
		asBody := appleScriptEscape(body)
		script := fmt.Sprintf(`display notification "%s" with title "%s"`, asBody, asTitle)
		cmd = exec.Command("osascript", "-e", script)
	case "linux":
		cmd = exec.Command("notify-send", title, body)
	case "windows":
		psTitle := strings.ReplaceAll(title, "'", "''")
		psBody := strings.ReplaceAll(body, "'", "''")
		psScript := fmt.Sprintf(
			`[System.Reflection.Assembly]::LoadWithPartialName('System.Windows.Forms'); $n=New-Object System.Windows.Forms.NotifyIcon; $n.BalloonTipTitle='%s'; $n.BalloonTipText='%s'; $n.Visible=$true; $n.ShowBalloonTip(5000)`,
			psTitle, psBody,
		)
		cmd = exec.Command("powershell", "-NoProfile", "-Command", psScript)
	default:
		debug.Log("notify", "desktop: unsupported OS %s", runtime.GOOS)
		return
	}

	if cmd == nil {
		return
	}

	if err := cmd.Run(); err != nil {
		debug.Log("notify", "desktop notification failed: %v", err)
	}
}
