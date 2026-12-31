package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/topcheer/ggcode/internal/session"
)

// newSessionCmd: session file maintenance. `slim` is the manual twin of the
// automatic post-resume slimming (internal/session/slim.go): it moves a
// session's pre-checkpoint history to history/<id>.jsonl and drops superseded
// checkpoint records so later loads read a small file.
func newSessionCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "session",
		Short: "Session file maintenance",
	}
	slim := &cobra.Command{
		Use:   "slim [session-id] [--all]",
		Short: "Move pre-checkpoint history out of session files so resumes read less",
		Long: `Rewrite session files so a resume reads only what context rebuild and the
transcript need: messages before the last compaction checkpoint (or before the
last 200 messages without one) move to history/<id>.jsonl, superseded
checkpoint records are dropped. Full loads (/export, team journals), session
search and session recall still see the archived history; the rebuilt context
is identical.

Resumes run this automatically once a file exceeds 2 MiB, and the first time
a build with slimming starts it trims every existing session in the
background; the command exists for bulk cleanup of sessions that are not
being opened. Files under the threshold are reported as "nothing to move".`,
		Args: cobra.MaximumNArgs(1),
		RunE: runSessionSlimCmd,
	}
	slim.Flags().Bool("all", false, "slim every session whose file qualifies (>= 2 MiB)")
	cmd.AddCommand(slim)
	return cmd
}

func runSessionSlimCmd(cmd *cobra.Command, args []string) error {
	all, _ := cmd.Flags().GetBool("all")
	if all && len(args) > 0 {
		return fmt.Errorf("pass either a session id or --all, not both")
	}
	if !all && len(args) == 0 {
		return fmt.Errorf("pass a session id or --all")
	}
	// The command does the migration's work itself, with per-session output.
	store, err := session.NewDefaultStore(session.NoSlimMigration)
	if err != nil {
		return err
	}
	// List schedules a background index-maintenance write; let it finish before
	// the process exits so a caller deleting the directory never races it.
	defer store.WaitMaintenance(10 * time.Second)
	var slimmer session.Slimer = store
	ids := args
	if all {
		list, err := store.List()
		if err != nil {
			return err
		}
		ids = nil
		for _, s := range list {
			if slimmer.NeedsSlim(s.ID) {
				ids = append(ids, s.ID)
			}
		}
	}
	var failed []string
	for _, id := range ids {
		id = strings.TrimSpace(id)
		res, err := slimmer.SlimSession(id)
		switch {
		case err != nil:
			failed = append(failed, id+": "+err.Error())
		case res == nil:
			cmd.Printf("%s: nothing to move\n", id)
		default:
			cmd.Printf("%s: moved %d messages to history (%s -> %s), dropped %d checkpoint record(s)\n",
				id, res.MovedMessages, slimHumanBytes(res.BeforeBytes), slimHumanBytes(res.AfterBytes), res.DroppedCheckpoints)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("%d session(s) failed:\n%s", len(failed), strings.Join(failed, "\n"))
	}
	return nil
}

func slimHumanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
