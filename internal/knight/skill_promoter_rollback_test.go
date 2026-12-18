package knight

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func promoteVersion(t *testing.T, p *Promoter, name, marker string) {
	t.Helper()
	staging, err := p.WriteStaging(name, "project", "---\nname: "+name+"\n---\n# "+name+"\nversion "+marker+"\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Promote(&SkillEntry{Name: name, Path: staging, Scope: "project", Staging: true}); err != nil {
		t.Fatal(err)
	}
}

func activeContent(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// promote A -> B, rollback -> A, rollback -> bounced back to B because the
// pre-rollback safety snapshot of B became the newest snapshot. A rollback
// must consume the top of the history: the next one goes further back or
// reports that the history is exhausted - never back to the version that was
// just rolled back from.
func TestRollbackTwiceDoesNotBounceBack(t *testing.T) {
	proj := t.TempDir()
	p := NewPromoter(proj, proj)
	promoteVersion(t, p, "deploy", "v1")
	promoteVersion(t, p, "deploy", "v2")
	active := filepath.Join(proj, ".ggcode", "skills", "deploy", "SKILL.md")
	entry := &SkillEntry{Name: "deploy", Path: active, Scope: "project"}

	if err := p.Rollback(entry); err != nil {
		t.Fatal(err)
	}
	if got := activeContent(t, active); !strings.Contains(got, "version v1") {
		t.Fatalf("first rollback restored %q, want v1", got)
	}

	err := p.Rollback(entry)
	if err == nil {
		got := activeContent(t, active)
		if strings.Contains(got, "version v2") {
			t.Fatalf("second rollback bounced back to the pre-rollback version: %q", got)
		}
		t.Fatalf("with no earlier snapshot the second rollback should fail, got %q", got)
	}
	if !strings.Contains(err.Error(), "history exhausted") && !strings.Contains(err.Error(), "no snapshots") {
		t.Fatalf("unexpected error for an exhausted history: %v", err)
	}
	if got := activeContent(t, active); !strings.Contains(got, "version v1") {
		t.Fatalf("failed rollback must leave the active version alone, got %q", got)
	}
}

func TestRollbackWalksBackThroughVersions(t *testing.T) {
	proj := t.TempDir()
	p := NewPromoter(proj, proj)
	for _, v := range []string{"v1", "v2", "v3"} {
		promoteVersion(t, p, "deploy", v)
	}
	active := filepath.Join(proj, ".ggcode", "skills", "deploy", "SKILL.md")
	entry := &SkillEntry{Name: "deploy", Path: active, Scope: "project"}
	for i, want := range []string{"v2", "v1"} {
		if err := p.Rollback(entry); err != nil {
			t.Fatalf("rollback %d: %v", i+1, err)
		}
		if got := activeContent(t, active); !strings.Contains(got, "version "+want) {
			t.Fatalf("rollback %d restored %q, want %s", i+1, got, want)
		}
	}
	if err := p.Rollback(entry); err == nil {
		t.Fatal("third rollback must report an exhausted history")
	}

	// a new promote resets the undo pointer: the next rollback undoes it
	promoteVersion(t, p, "deploy", "v4")
	if err := p.Rollback(entry); err != nil {
		t.Fatal(err)
	}
	if got := activeContent(t, active); !strings.Contains(got, "version v1") {
		t.Fatalf("rollback after a promote restored %q, want v1 (the version the promote replaced)", got)
	}
}

// A staging draft written between rollbacks does not reset the undo pointer.
func TestRollbackIgnoresStagingWriteBetweenRollbacks(t *testing.T) {
	proj := t.TempDir()
	p := NewPromoter(proj, proj)
	promoteVersion(t, p, "deploy", "v1")
	promoteVersion(t, p, "deploy", "v2")
	active := filepath.Join(proj, ".ggcode", "skills", "deploy", "SKILL.md")
	entry := &SkillEntry{Name: "deploy", Path: active, Scope: "project"}
	if err := p.Rollback(entry); err != nil {
		t.Fatal(err)
	}
	if _, err := p.WriteStaging("deploy", "project", "---\nname: deploy\n---\ndraft\n"); err != nil {
		t.Fatal(err)
	}
	if err := p.Rollback(entry); err == nil {
		got := activeContent(t, active)
		if strings.Contains(got, "version v2") {
			t.Fatalf("staging write reset the undo pointer; bounced back to %q", got)
		}
	}
	if got := activeContent(t, active); !strings.Contains(got, "version v1") {
		t.Fatalf("active version changed unexpectedly: %q", got)
	}
}
