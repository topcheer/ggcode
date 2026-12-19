package daemon

import (
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/topcheer/ggcode/internal/debug"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/safego"
)

var osStartProcess = os.StartProcess

var testProcessCmdline func(int) string

type DaemonInfo struct {
	PID        int       `json:"pid"`
	SessionID  string    `json:"session_id"`
	WorkingDir string    `json:"working_dir"`
	StartedAt  time.Time `json:"started_at"`
}

func daemonDir() (string, error) {
	dir := filepath.Join(config.ConfigDir(), "daemon")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("creating daemon dir: %w", err)
	}
	return dir, nil
}

func workDirHash(workingDir string) string {
	h := md5.Sum([]byte(workingDir))
	return fmt.Sprintf("%x", h)[:12]
}

func PIDFilePath(workingDir string) (string, error) {
	dir, err := daemonDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, workDirHash(workingDir)+".pid"), nil
}

func LogFilePath(workingDir string) (string, error) {
	dir, err := daemonDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, workDirHash(workingDir)+".log"), nil
}

// WritePIDFile records the daemon for workingDir in path and returns the handle
// that holds the slot's lock. The caller keeps that handle open for as long as
// the slot must stay reserved and Close()s it to release the lock; the handle
// used to be leaked (never closed), so the guard against a concurrent fork
// only held by accident until the parent exited. A second writer on a locked
// path gets an error instead of overwriting the winner's PID file.
func WritePIDFile(path string, pid int, sessionID, workingDir string) (*os.File, error) {

	f, err := openPIDFile(path)
	if err != nil {
		return nil, err
	}

	if err := flockNonBlocking(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("daemon slot already locked (concurrent fork): %w", err)
	}

	info := DaemonInfo{
		PID:        pid,
		SessionID:  sessionID,
		WorkingDir: workingDir,
		StartedAt:  time.Now(),
	}
	data, err := json.Marshal(info)
	if err != nil {
		f.Close()
		return nil, err
	}

	if _, err := f.Seek(0, 0); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Truncate(0); err != nil {
		f.Close()
		return nil, err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return nil, err
	}

	return f, nil
}

func ReadPIDFile(path string) (*DaemonInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var info DaemonInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

func CheckExistingDaemon(workingDir string) (int, error) {
	pidPath, err := PIDFilePath(workingDir)
	if err != nil {
		return 0, err
	}
	info, err := ReadPIDFile(pidPath)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		var syntaxErr *json.SyntaxError
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &syntaxErr) || errors.As(err, &typeErr) {

			_ = os.Remove(pidPath)
			return 0, nil
		}

		debug.Log("daemon", "PID file %s unreadable (transient/permission); NOT removing: %v", pidPath, err)
		return 0, fmt.Errorf("reading PID file %s: %w", pidPath, err)
	}

	proc, err := os.FindProcess(info.PID)
	if err != nil {
		return 0, nil
	}

	if err := checkProcessAlive(proc); err != nil {

		_ = os.Remove(pidPath)
		return 0, nil
	}

	if !daemonIdentityMatches(info.PID, workingDir) {
		debug.Log("daemon", "PID %d alive but not a ggcode daemon (recycled PID); cleaning stale PID file %s", info.PID, pidPath)
		_ = os.Remove(pidPath)
		return 0, nil
	}
	return info.PID, nil
}

func daemonIdentityMatches(pid int, workingDir string) bool {
	var cmdline string
	if testProcessCmdline != nil {
		cmdline = testProcessCmdline(pid)
	} else {
		cmdline = processCmdline(pid)
	}
	if cmdline != "" {

		if strings.Contains(cmdline, "--__daemonized") || strings.Contains(cmdline, "ggcode[") {
			return true
		}

		base := strings.ToLower(strings.TrimSpace(cmdline))
		if strings.HasSuffix(base, ".exe") {
			base = strings.TrimSuffix(base, ".exe")
		}
		return base == "ggcode" || strings.HasPrefix(base, "ggcode-")
	}

	_ = workingDir
	proc, err := os.FindProcess(pid)
	if err != nil {

		debug.Log("daemon", "daemonIdentityMatches: PID %d not found (os.FindProcess error)", pid)
		return false
	}
	if err := checkProcessAlive(proc); err != nil {

		debug.Log("daemon", "daemonIdentityMatches: PID %d signal-0 check failed (process dead)", pid)
		return false
	}

	debug.Log("daemon", "daemonIdentityMatches: PID %d alive, PID file present; assuming daemon (cmdline unavailable)", pid)
	return true
}

func EnsureDaemonSlot(workingDir string) error {
	pid, err := CheckExistingDaemon(workingDir)
	if err != nil {
		return fmt.Errorf("checking existing daemon: %w", err)
	}
	if pid != 0 {
		return fmt.Errorf("daemon already running for %s (pid %d)", workingDir, pid)
	}
	return nil
}

func backgroundStdin() (*os.File, error) {
	return os.OpenFile(os.DevNull, os.O_RDWR, 0)
}

// backgroundExitGrace is how long ForkIntoBackground watches the forked child
// for an exit on its own (flag validation, bad config, port in use, ...). The
// daemon runs indefinitely, so surviving the window is the success path. A
// variable so tests can widen it.
var backgroundExitGrace = 400 * time.Millisecond

// DaemonChildArgv builds the argv for the re-exec'd background daemon from the
// parent's os.Args plus the fresh extraArgs. Flags the parent process owns are
// dropped from the copy so the child never inherits a stale value that
// conflicts with extraArgs: --resume / --resume-picker / --new-session are
// mutually exclusive in the daemon command (the child used to die with
// "[resume resume-picker] were all set" when the TUI had been started with
// one of them and detached with 'd', or for `daemon -b --resume-picker`), and
// --__daemonized is set by this fork itself. --follow and --etunnel are dropped
// as well: the daemon's follow state is toggled with 'f' after startup, so the
// inherited copy can be stale and the caller passes the live value in
// extraArgs. argv[0] is left for the caller.
func DaemonChildArgv(parentArgs []string, extraArgs ...string) []string {
	args := make([]string, 0, len(parentArgs)+len(extraArgs)+1)
	for i := 0; i < len(parentArgs); i++ {
		if strip, skipNext := daemonInheritedFlag(parentArgs[i]); strip {
			// `--resume <id>`: the value is the next token when it is not a flag.
			if skipNext && i+1 < len(parentArgs) && !strings.HasPrefix(parentArgs[i+1], "-") {
				i++
			}
			continue
		}
		args = append(args, parentArgs[i])
	}
	args = append(args, "--__daemonized")
	return append(args, extraArgs...)
}

// daemonInheritedFlag reports whether arg is a flag the background child must
// not inherit from its parent, and whether the flag takes its value from the
// following token (bare `--resume`, no `=`).
//
// Besides the session selectors, the runtime-toggled daemon state is dropped
// too: follow is switched with 'f' after startup, so the `--follow` the parent
// was started with is stale in either direction by the time 'd' forks, and the
// fork must hand the child the live value instead (daemonHandoff.detachFlags).
// `--etunnel` goes the same way so both the 'd' fork and the 'r' restart pass
// it explicitly rather than one side relying on argv inheritance.
func daemonInheritedFlag(arg string) (strip, skipNext bool) {
	name := arg
	if eq := strings.IndexByte(arg, '='); eq >= 0 {
		name = arg[:eq]
	}
	switch name {
	case "--resume":
		return true, !strings.Contains(arg, "=")
	case "--resume-picker", "--new-session", "--__daemonized", "--follow", "--etunnel":
		return true, false
	}
	return false, false
}

// daemonSlotFile is the handle holding the working-dir slot lock taken by the
// last ForkIntoBackground in this process. It stays open for the life of the
// process: the lock is what stops a concurrent fork from claiming the same
// slot, and closing it early would reopen that window while we are still
// alive. ForkIntoBackground runs once per parent, so one slot suffices.
var daemonSlotFile *os.File

// waitForImmediateExit reports how the child exited when that happens within
// backgroundExitGrace; nil means it is still running (normal for a daemon).
// Watching also reaps the child, so no zombie is left behind either way.
func waitForImmediateExit(process *os.Process) error {
	done := make(chan error, 1)
	safego.Go("daemon.background.exitWatch", func() {
		state, err := process.Wait()
		switch {
		case err != nil:
			done <- err
		case state != nil:
			done <- fmt.Errorf("%v", state)
		default:
			done <- nil
		}
	})
	select {
	case err := <-done:
		return err
	case <-time.After(backgroundExitGrace):
		return nil
	}
}

func ForkIntoBackground(cfgFile, workingDir, sessionID string, extraArgs ...string) (int, error) {
	executable, err := os.Executable()
	if err != nil {
		return 0, fmt.Errorf("finding executable: %w", err)
	}

	dirname := filepath.Base(workingDir)
	displayName := "ggcode[" + dirname + "]"

	parentArgs := os.Args
	if len(parentArgs) == 0 {
		parentArgs = []string{executable}
	}
	args := DaemonChildArgv(parentArgs, extraArgs...)
	args[0] = displayName

	logPath, err := LogFilePath(workingDir)
	if err != nil {
		return 0, fmt.Errorf("resolving log path: %w", err)
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return 0, fmt.Errorf("opening log file: %w", err)
	}

	pidPath, err := PIDFilePath(workingDir)
	if err != nil {
		return 0, fmt.Errorf("resolving PID path: %w", err)
	}

	stdin, err := backgroundStdin()
	if err != nil {
		logFile.Close()
		return 0, fmt.Errorf("opening %s for daemon stdin: %w", os.DevNull, err)
	}

	procAttr := &os.ProcAttr{
		Dir: workingDir,
		Env: os.Environ(),
		Files: []*os.File{
			stdin,
			logFile,
			logFile,
		},
		Sys: newBackgroundSysProcAttr(),
	}

	process, err := osStartProcess(executable, args, procAttr)
	stdin.Close()
	logFile.Close()
	if err != nil {

		_ = os.Remove(pidPath)
		return 0, fmt.Errorf("starting background process: %w", err)
	}

	// The child validates its flags before anything else; if it dies at once
	// the caller must not announce a successful background switch for a PID
	// that no longer exists.
	if exitErr := waitForImmediateExit(process); exitErr != nil {
		_ = os.Remove(pidPath)
		return 0, fmt.Errorf("background daemon exited immediately: %w", exitErr)
	}

	slotFile, err := WritePIDFile(pidPath, process.Pid, sessionID, workingDir)
	if err != nil {
		// Another fork won the slot while our child was starting up: the child
		// just launched is the duplicate, so take it down (the exit watcher
		// goroutine reaps it) and report the failure instead of announcing a
		// background switch to a daemon that will never own the PID file.
		debug.Log("daemon", "could not lock PID file: %v", err)
		_ = process.Kill()
		return 0, fmt.Errorf("locking daemon slot: %w", err)
	}
	if daemonSlotFile != nil {
		_ = daemonSlotFile.Close()
	}
	daemonSlotFile = slotFile

	return process.Pid, nil
}

func CleanupDaemon(workingDir string) {
	pidPath, err := PIDFilePath(workingDir)
	if err != nil {
		return
	}
	info, err := ReadPIDFile(pidPath)
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		var syntaxErr *json.SyntaxError
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &syntaxErr) || errors.As(err, &typeErr) {

			_ = os.Remove(pidPath)
			return
		}

		debug.Log("daemon", "CleanupDaemon: PID file %s unreadable, NOT removing: %v", pidPath, err)
		return
	}
	if info.PID != os.Getpid() {
		debug.Log("daemon", "CleanupDaemon: PID file %s owned by pid %d (not us %d); keeping it", pidPath, info.PID, os.Getpid())
		return
	}
	_ = os.Remove(pidPath)
}
