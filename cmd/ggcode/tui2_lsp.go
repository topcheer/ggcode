package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/lsp"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/util"
)

// lspProvider maps the engine's workspace detection into /lsp panel rows
// (tui2-retirement S5#12): one row per language with evidence in the
// workspace, its state, the binary it resolved to and the install commands the
// panel's i can run. refresh drops the engine's probe cache first (the panel's
// r, or the probe after an install) so a binary that just appeared is found
// without waiting out the ten-minute TTL.
func lspProvider(workspace string, refresh bool) []tui2.LSPServerInfo {
	if refresh {
		lsp.InvalidateProbeCache()
	}
	status := lsp.DetectWorkspaceStatus(workspace)
	overrides := lsp.ServerOverrides()
	live := lsp.LiveServers(status.Workspace)
	infos := make([]tui2.LSPServerInfo, 0, len(status.Languages))
	for _, lang := range status.Languages {
		infos = append(infos, lspServerInfo(lang, overrides[lang.ID], live))
	}
	return infos
}

// lspServerInfo is one detected language turned into a panel row. A server
// configured through lsp_servers.<id> is judged by its configured binary (a
// missing one is "failed", since the configuration points at it); otherwise
// the engine's detection decides between ready, not installed (an install
// command exists) and unavailable (no automatic install on this platform). A
// live process adds its pid and, when it exited or is still initializing,
// overrides a ready row with failed / connecting.
func lspServerInfo(lang lsp.LanguageStatus, override config.LSPServerConfig, live []lsp.LiveServer) tui2.LSPServerInfo {
	info := tui2.LSPServerInfo{
		ID:          lang.ID,
		DisplayName: lang.DisplayName,
		Binary:      lang.Binary,
		Evidence:    lang.Evidence,
		InstallHint: lspHintMessage(lang.InstallHint),
	}
	for _, opt := range lang.InstallOptions {
		if !lspInstallableCommand(opt.Command) {
			continue
		}
		info.InstallOptions = append(info.InstallOptions, tui2.LSPInstallOption{
			ID: opt.ID, Label: opt.Label, Command: opt.Command, Recommended: opt.Recommended, Scope: string(opt.Scope),
		})
	}
	if binary := strings.TrimSpace(override.Binary); binary != "" {
		info.Override = true
		info.Binary = binary
		info.State = tui2.LSPFailed
		if lspBinaryRunnable(binary) {
			info.State = tui2.LSPReady
		}
	} else if lang.Available {
		info.State = tui2.LSPReady
	} else if len(info.InstallOptions) > 0 {
		info.State = tui2.LSPNotInstalled
	} else {
		info.State = tui2.LSPUnavailable
	}
	for _, server := range live {
		if !lspLiveMatches(server, lang.ID, info.Binary) {
			continue
		}
		info.PID = server.PID
		if info.State != tui2.LSPReady {
			continue
		}
		switch server.State {
		case lsp.LiveFailed:
			info.State = tui2.LSPFailed
		case lsp.LiveConnecting:
			info.State = tui2.LSPConnecting
		}
	}
	return info
}

// lspLiveMatches tells whether a live session belongs to a language row: by
// language id, or by binary name (the TypeScript server's sessions are filed
// under "javascript" for .js files, and the row only knows the binary).
func lspLiveMatches(server lsp.LiveServer, languageID, binary string) bool {
	if server.LanguageID == languageID {
		return true
	}
	binary = strings.TrimSpace(binary)
	return binary != "" && strings.EqualFold(filepath.Base(server.Binary), filepath.Base(binary))
}

// lspInstallableCommand reports whether an install option carries a real
// command: the engine writes an "echo '…' >&2; exit 1" (PowerShell:
// "Write-Error '…'; exit 1") placeholder for a platform it cannot install on.
func lspInstallableCommand(command string) bool {
	command = strings.TrimSpace(command)
	return command != "" && !strings.HasPrefix(command, "echo ") && !strings.HasPrefix(command, "Write-Error ")
}

// lspHintMessage strips the engine's not-installable placeholder down to the
// sentence it carries, so the panel shows the instruction instead of a shell
// snippet. Any other hint passes through.
func lspHintMessage(hint string) string {
	hint = strings.TrimSpace(hint)
	switch {
	case strings.HasPrefix(hint, "Write-Error '") && strings.HasSuffix(hint, "'; exit 1"):
		return strings.TrimSuffix(strings.TrimPrefix(hint, "Write-Error '"), "'; exit 1")
	case strings.HasPrefix(hint, "echo '") && strings.HasSuffix(hint, "' >&2; exit 1"):
		return strings.TrimSuffix(strings.TrimPrefix(hint, "echo '"), "' >&2; exit 1")
	}
	return hint
}

// lspBinaryRunnable mirrors the engine's executable check for a configured
// binary: a path (anything with a separator) must be an executable file, a
// bare name is looked up on PATH.
func lspBinaryRunnable(binary string) bool {
	binary = strings.TrimSpace(binary)
	if binary == "" {
		return false
	}
	if !strings.ContainsRune(binary, os.PathSeparator) && !strings.ContainsRune(binary, '/') {
		_, err := exec.LookPath(binary)
		return err == nil
	}
	info, err := os.Stat(binary)
	if err != nil || info.IsDir() {
		return false
	}
	return runtime.GOOS == "windows" || info.Mode().Perm()&0111 != 0
}

const lspInstallTimeout = 10 * time.Minute

// lspInstall runs one install option of a language server in the workspace,
// the way the desktop bridge does, and drops the engine's probe cache so the
// next probe sees the new binary. The command is the engine's own (go install
// …, npm install -g …, brew install …); its combined output is returned for
// the transcript row.
func lspInstall(workspace, languageID, optionID string) (string, error) {
	workspace = strings.TrimSpace(workspace)
	opts := lsp.GetInstallOptions(languageID, workspace)
	var selected *lsp.InstallOption
	for i := range opts {
		if optionID != "" && opts[i].ID == optionID {
			selected = &opts[i]
			break
		}
		if optionID == "" && opts[i].Recommended {
			selected = &opts[i]
			break
		}
	}
	if selected == nil && optionID == "" && len(opts) > 0 {
		selected = &opts[0]
	}
	if selected == nil {
		return "", fmt.Errorf("no install option %q for %s in this workspace", optionID, languageID)
	}
	command := strings.TrimSpace(selected.Command)
	if !lspInstallableCommand(command) {
		return "", fmt.Errorf("no automatic install for %s on this platform", languageID)
	}
	debug.Log("lsp", "installing %s (%s): %s", languageID, selected.ID, command)
	defer lsp.InvalidateProbeCache()
	ctx, cancel := context.WithTimeout(context.Background(), lspInstallTimeout)
	defer cancel()
	cmd, _, err := util.NewShellCommandContext(ctx, command)
	if err != nil {
		return "", err
	}
	cmd.Dir = workspace
	cmd.WaitDelay = 30 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		debug.Log("lsp", "install %s failed: %v", languageID, err)
	}
	return string(out), err
}
