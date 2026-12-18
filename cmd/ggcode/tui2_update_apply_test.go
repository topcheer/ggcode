package main

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/update"
)

// fakeUpdatePreparer stands in for *update.Service so the /update handoff can
// be exercised without downloading or replacing the test binary.
type fakeUpdatePreparer struct {
	prepared      update.PreparedUpdate
	prepareErr    error
	applyErr      error
	prepareResume []string
	applied       []update.PreparedUpdate
}

func (f *fakeUpdatePreparer) Prepare(ctx context.Context, resumeID string) (update.PreparedUpdate, error) {
	f.prepareResume = append(f.prepareResume, resumeID)
	return f.prepared, f.prepareErr
}

func (f *fakeUpdatePreparer) ApplyBinary(p update.PreparedUpdate) error {
	f.applied = append(f.applied, p)
	return f.applyErr
}

// recordingOps builds updateRestartOps that append each step to order; exec
// returns execErr and records the binary it was asked to run.
func recordingOps(order *[]string, execErr error) updateRestartOps {
	return updateRestartOps{
		apply: func(p update.PreparedUpdate) error {
			*order = append(*order, "apply:"+p.Version)
			return nil
		},
		resolve: func() (string, error) {
			*order = append(*order, "resolve")
			return "/opt/ggcode/bin/ggcode-new", nil
		},
		recordFail: func(stage string, err error) {
			*order = append(*order, "fail:"+stage)
		},
		exec: func(binary string, args []string, env []string) error {
			*order = append(*order, "exec:"+binary)
			return execErr
		},
	}
}

// The staged binary must be swapped in (ApplyBinary) before the exec target is
// resolved, and the exec must use the resolved (new) path, not os.Executable().
func TestTUI2ApplyPreparedUpdateAppliesThenExecsResolvedBinary(t *testing.T) {
	var order []string
	svc := &fakeUpdatePreparer{prepared: update.PreparedUpdate{Version: "9.9.9", ManifestPath: "manifest.json"}}
	args := []string{"--tui=opentui", "--resume", "s1"}
	msg, err := applyPreparedUpdate(context.Background(), svc, "s1", args, recordingOps(&order, nil), func() {
		order = append(order, "release")
	})
	if err != nil {
		t.Fatalf("applyPreparedUpdate: %v", err)
	}
	want := []string{"apply:9.9.9", "resolve", "release", "exec:/opt/ggcode/bin/ggcode-new"}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("step order = %v, want %v", order, want)
	}
	if !reflect.DeepEqual(svc.prepareResume, []string{"s1"}) {
		t.Fatalf("Prepare resume ids = %v, want [s1]", svc.prepareResume)
	}
	if !strings.Contains(msg, "9.9.9") {
		t.Fatalf("message %q should name the prepared version", msg)
	}
}

// When the staged binary cannot be swapped in the process keeps serving the
// old image: the failure is recorded for the restart handshake (#5753) and no
// exec happens (exec'ing os.Executable() would just relaunch the old version).
func TestTUI2ApplyPreparedUpdateDoesNotExecWhenApplyFails(t *testing.T) {
	boom := errors.New("replace /usr/local/bin/ggcode: text file busy")
	var order []string
	var failedStage string
	var failedErr error
	svc := &fakeUpdatePreparer{prepared: update.PreparedUpdate{Version: "9.9.9"}}
	ops := recordingOps(&order, nil)
	ops.apply = func(p update.PreparedUpdate) error {
		order = append(order, "apply")
		return boom
	}
	ops.recordFail = func(stage string, err error) {
		order = append(order, "fail:"+stage)
		failedStage, failedErr = stage, err
	}
	_, err := applyPreparedUpdate(context.Background(), svc, "s1", nil, ops, func() {
		order = append(order, "release")
	})
	if err == nil || !errors.Is(err, boom) {
		t.Fatalf("error = %v, want one wrapping %v", err, boom)
	}
	want := []string{"apply", "fail:apply-binary"}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("step order = %v, want %v (no resolve/exec/release after a failed apply)", order, want)
	}
	if failedStage != "apply-binary" || !errors.Is(failedErr, boom) {
		t.Fatalf("recordFail called with (%q, %v), want (apply-binary, %v)", failedStage, failedErr, boom)
	}
}

// A Prepare failure (download, up-to-date, unwritable dir) must stop the
// sequence before anything touches the installed binary or the locks.
func TestTUI2ApplyPreparedUpdatePrepareFailureStopsSequence(t *testing.T) {
	boom := errors.New("download: 403")
	var order []string
	svc := &fakeUpdatePreparer{prepareErr: boom}
	_, err := applyPreparedUpdate(context.Background(), svc, "s1", nil, recordingOps(&order, nil), func() {
		order = append(order, "release")
	})
	if err == nil || !errors.Is(err, boom) {
		t.Fatalf("error = %v, want %v", err, boom)
	}
	if len(order) != 0 {
		t.Fatalf("steps after Prepare failure = %v, want none", order)
	}
	if len(svc.applied) != 0 {
		t.Fatalf("ApplyBinary must not run after a Prepare failure")
	}
}

// A failed exec keeps the process alive; the error is surfaced and the locks
// were released exactly once right before the attempt.
func TestTUI2ApplyPreparedUpdateSurfacesExecFailure(t *testing.T) {
	boom := errors.New("fork/exec: permission denied")
	var order []string
	svc := &fakeUpdatePreparer{prepared: update.PreparedUpdate{Version: "9.9.9"}}
	_, err := applyPreparedUpdate(context.Background(), svc, "s1", nil, recordingOps(&order, boom), func() {
		order = append(order, "release")
	})
	if err == nil || !errors.Is(err, boom) {
		t.Fatalf("error = %v, want one wrapping %v", err, boom)
	}
	want := []string{"apply:9.9.9", "resolve", "release", "exec:/opt/ggcode/bin/ggcode-new"}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("step order = %v, want %v", order, want)
	}
}

// The live ops must be fully wired: apply goes through the service, resolve
// finds the running executable, and failures are recorded via restart.
func TestTUI2LiveUpdateRestartOpsWired(t *testing.T) {
	svc := update.NewService("1.0.0", "", "", "")
	ops := liveUpdateRestartOps(svc)
	if ops.apply == nil || ops.recordFail == nil || ops.exec == nil {
		t.Fatalf("live ops must wire apply/recordFail/exec: %#v", ops)
	}
	binary, err := ops.resolve()
	if err != nil || binary == "" {
		t.Fatalf("resolve = %q, %v; want the running executable", binary, err)
	}
}
