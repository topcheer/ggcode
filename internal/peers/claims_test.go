package peers

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func openTestClaims(t *testing.T) (*Claims, string) {
	t.Helper()
	dir := t.TempDir()
	c, err := OpenClaims(dir)
	if err != nil {
		t.Fatal(err)
	}
	return c, dir
}

func claimsFileOf(t *testing.T, dir string) claimsFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, ClaimsFile))
	if err != nil {
		t.Fatal(err)
	}
	var f claimsFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("claims.json is not the persisted shape: %v", err)
	}
	return f
}

func TestClaimsClaimExtendExpirePrune(t *testing.T) {
	c, dir := openTestClaims(t)
	base := time.Date(2026, 12, 27, 14, 0, 0, 0, time.UTC)
	now := base
	c.now = func() time.Time { return now }

	// Nothing claimed: no holder, rev 0, and no file until the first write.
	if h, live := c.Holder("/w/a.go"); h != "" || live {
		t.Fatalf("empty store holder = %q, %v", h, live)
	}
	if snap := c.Snapshot(); snap.Rev != 0 || len(snap.Claims) != 0 || snap.Claims == nil {
		t.Fatalf("empty snapshot = %+v", snap)
	}
	if _, err := os.Stat(filepath.Join(dir, ClaimsFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("claims.json must be created on the first write, stat err = %v", err)
	}

	// Relative paths resolve against the working directory; duplicates and
	// blanks collapse; ttl 0 means the default.
	snap, err := c.Claim("alice", []string{" a.go ", "./a.go", ""}, 0)
	if err != nil {
		t.Fatal(err)
	}
	wd, _ := os.Getwd()
	a := filepath.Join(wd, "a.go")
	if snap.Rev != 1 || len(snap.Claims) != 1 {
		t.Fatalf("snapshot after the first claim = %+v", snap)
	}
	got := snap.Claims[0]
	if got.Holder != "alice" || !got.Live || len(got.Paths) != 1 || got.Paths[0] != a || !got.ExpiresAt.Equal(base.Add(DefaultClaimTTL)) {
		t.Fatalf("claim = %+v, want alice on %s until %s", got, a, base.Add(DefaultClaimTTL))
	}
	if h, live := c.Holder(a); h != "alice" || !live {
		t.Fatalf("holder = %q, %v", h, live)
	}
	if f := claimsFileOf(t, dir); f.Rev != 1 || len(f.Claims) != 1 || f.Claims[0].Path != a || f.Claims[0].Holder != "alice" {
		t.Fatalf("claims.json = %+v", f)
	}

	// Re-claiming extends (a longer ttl moves the expiry) ...
	now = base.Add(10 * time.Minute)
	snap, err = c.Claim("alice", []string{a}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Rev != 2 || !snap.Claims[0].ExpiresAt.Equal(base.Add(70*time.Minute)) {
		t.Fatalf("extended claim = %+v", snap)
	}
	// ... and never shortens.
	snap, err = c.Claim("alice", []string{a}, DefaultClaimTTL)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Claims[0].ExpiresAt.Equal(base.Add(70 * time.Minute)) {
		t.Fatalf("a shorter re-claim must not shorten: %+v", snap.Claims[0])
	}

	// Bounds: longer than the maximum is clamped, negative means the default.
	b := filepath.Join(wd, "b.go")
	snap, err = c.Claim("bob", []string{b}, 8*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Rev != 3 || !snap.Claims[1].ExpiresAt.Equal(now.Add(MaxClaimTTL)) {
		t.Fatalf("clamped claim = %+v", snap)
	}
	snap, _ = c.Claim("carol", []string{filepath.Join(wd, "c.go")}, -time.Minute)
	if !snap.Claims[2].ExpiresAt.Equal(now.Add(DefaultClaimTTL)) {
		t.Fatalf("negative ttl must mean the default: %+v", snap.Claims[2])
	}

	// Expired: not live (the holder is still named), listed with live=false,
	// and pruned by the next write. Alice (70m) and carol (40m) are gone at
	// 71m, bob holds for four hours.
	now = base.Add(71 * time.Minute)
	if h, live := c.Holder(a); h != "alice" || live {
		t.Fatalf("expired claim holder = %q, %v; want alice, not live", h, live)
	}
	snap = c.Snapshot()
	if len(snap.Claims) != 3 || snap.Claims[0].Live || !snap.Claims[1].Live || snap.Claims[2].Live {
		t.Fatalf("expired claims must stay listed until pruned: %+v", snap)
	}
	d := filepath.Join(wd, "d.go")
	snap, err = c.Claim("dave", []string{d}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Rev != 5 || len(snap.Claims) != 2 {
		t.Fatalf("the next write must prune the expired claims: %+v", snap)
	}
	for _, cl := range snap.Claims {
		if cl.Holder == "alice" || cl.Holder == "carol" || !cl.Live {
			t.Fatalf("an expired claim survived the prune: %+v", cl)
		}
	}
	if f := claimsFileOf(t, dir); f.Rev != 5 || len(f.Claims) != 2 {
		t.Fatalf("claims.json after pruning = %+v", f)
	}
}

func TestClaimsDirectoryCoversChildren(t *testing.T) {
	c, dir := openTestClaims(t)
	pkg := filepath.Join(dir, "pkg")
	sub := filepath.Join(pkg, "sub")
	if _, err := c.Claim("alice", []string{pkg + string(filepath.Separator)}, 0); err != nil {
		t.Fatal(err)
	}
	// The directory and everything below it (at any depth) is alice's.
	for _, p := range []string{pkg, sub, filepath.Join(sub, "x.go")} {
		if h, live := c.Holder(p); h != "alice" || !live {
			t.Fatalf("holder of %s = %q, %v; want alice, live", p, h, live)
		}
	}
	// So bob cannot claim a child, the directory, or a directory above it.
	for _, p := range []string{sub, filepath.Join(sub, "x.go"), pkg, dir} {
		_, err := c.Claim("bob", []string{p}, 0)
		if err == nil || !strings.Contains(err.Error(), p+" claimed by alice until ") {
			t.Fatalf("claiming %s under alice's directory: err = %v", p, err)
		}
		if !rfc3339RE.MatchString(err.Error()) {
			t.Fatalf("the conflict must name the expiry: %v", err)
		}
	}
	// A sibling directory is free, and a name that merely shares a prefix is
	// not a child.
	if _, err := c.Claim("bob", []string{filepath.Join(dir, "other", "y.go")}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Claim("bob", []string{dir + "2"}, 0); err != nil {
		t.Fatalf("a shared prefix is not a child: %v", err)
	}
	// All-or-nothing: one conflicting path fails the whole call and records
	// nothing.
	free := filepath.Join(dir, "free.go")
	if _, err := c.Claim("carol", []string{free, filepath.Join(sub, "x.go")}, 0); err == nil {
		t.Fatal("a claim touching a foreign live claim must fail")
	}
	if h, live := c.Holder(free); h != "" || live {
		t.Fatalf("a failed claim recorded %q on %s", h, free)
	}
	// Release: a file frees the directory claim that covered it.
	if err := c.Release("alice", []string{filepath.Join(sub, "x.go")}); err != nil {
		t.Fatal(err)
	}
	if h, live := c.Holder(pkg); h != "" || live {
		t.Fatalf("releasing a covered file must free the directory claim: %q, %v", h, live)
	}
	// Now the child is free.
	if _, err := c.Claim("bob", []string{filepath.Join(sub, "x.go")}, 0); err != nil {
		t.Fatal(err)
	}
}

// rfc3339RE matches the RFC3339 expiry the conflict error names.
var rfc3339RE = regexp.MustCompile(`until \d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2})?`)

func TestClaimsReleaseAndReleaseAll(t *testing.T) {
	c, _ := openTestClaims(t)
	wd, _ := os.Getwd()
	r := filepath.Join(wd, "r")
	paths := []string{filepath.Join(r, "a.go"), filepath.Join(r, "b.go"), filepath.Join(wd, "s", "c.go")}
	if _, err := c.Claim("alice", paths, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Claim("bob", []string{filepath.Join(r, "d.go")}, 0); err != nil {
		t.Fatal(err)
	}
	// Releasing the directory frees a.go and b.go; c.go and bob's d.go stay.
	if err := c.Release("alice", []string{r}); err != nil {
		t.Fatal(err)
	}
	snap := c.Snapshot()
	if len(snap.Claims) != 2 || snap.Claims[0].Holder != "alice" || snap.Claims[1].Holder != "bob" ||
		len(snap.Claims[0].Paths) != 1 || snap.Claims[0].Paths[0] != paths[2] {
		t.Fatalf("after the release: %+v", snap)
	}
	// ReleaseAll drops the rest of alice's claims and nothing of bob's.
	if err := c.ReleaseAll("alice"); err != nil {
		t.Fatal(err)
	}
	snap = c.Snapshot()
	if len(snap.Claims) != 1 || snap.Claims[0].Holder != "bob" || snap.Rev != 4 {
		t.Fatalf("after ReleaseAll: %+v", snap)
	}
	// Releasing what nobody holds is fine and writes nothing.
	if err := c.Release("alice", paths); err != nil {
		t.Fatal(err)
	}
	if err := c.ReleaseAll("alice"); err != nil {
		t.Fatal(err)
	}
	if c.Snapshot().Rev != 4 {
		t.Fatal("a no-op release must not bump the rev")
	}
	// Validation.
	if _, err := c.Claim("  ", paths, 0); err == nil {
		t.Fatal("an empty agent must be refused")
	}
	if _, err := c.Claim("alice", []string{"  "}, 0); err == nil {
		t.Fatal("an empty path list must be refused")
	}
	if err := c.Release("", paths); err == nil {
		t.Fatal("an empty agent must be refused")
	}
	if err := c.ReleaseAll(""); err == nil {
		t.Fatal("an empty agent must be refused")
	}
}

func TestClaimsCASRevMismatch(t *testing.T) {
	// Two stores on the same Room dir stand in for two processes.
	dir := t.TempDir()
	a, err := OpenClaims(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := OpenClaims(dir)
	if err != nil {
		t.Fatal(err)
	}
	wd, _ := os.Getwd()
	p := filepath.Join(wd, "cas.go")
	if _, err := a.Claim("alice", []string{p}, 0); err != nil {
		t.Fatal(err)
	}
	// b's view is stale (rev 0, the file has rev 1): refused, told to retry,
	// and reloaded.
	_, err = b.Claim("bob", []string{p}, 0)
	if !errors.Is(err, ErrClaimsRevMismatch) || !strings.Contains(err.Error(), "claims: rev mismatch, retry") {
		t.Fatalf("stale writer err = %v, want ErrClaimsRevMismatch", err)
	}
	if h, live := b.Holder(p); h != "alice" || !live {
		t.Fatalf("the stale store must reload: holder = %q, %v", h, live)
	}
	if b.Snapshot().Rev != 1 {
		t.Fatalf("reloaded rev = %d, want 1", b.Snapshot().Rev)
	}
	// The retry runs on the current state: the real answer is the conflict.
	_, err = b.Claim("bob", []string{p}, 0)
	if err == nil || !strings.Contains(err.Error(), "claimed by alice until ") {
		t.Fatalf("retry err = %v, want the conflict", err)
	}
	// A stale release is refused as well; ReleaseAll retries by itself.
	q := filepath.Join(wd, "cas2.go")
	if _, err := a.Claim("bob", []string{q}, 0); err != nil {
		t.Fatal(err)
	}
	if err := b.Release("bob", []string{q}); !errors.Is(err, ErrClaimsRevMismatch) {
		t.Fatalf("stale release err = %v, want ErrClaimsRevMismatch", err)
	}
	if err := b.ReleaseAll("bob"); err != nil {
		t.Fatalf("ReleaseAll must retry once on a stale view: %v", err)
	}
	if h, live := b.Holder(q); h != "" || live {
		t.Fatalf("bob's claim survived ReleaseAll: %q, %v", h, live)
	}
	// The file is at the rev the last writer set; a fresh store reads it.
	if f := claimsFileOf(t, dir); f.Rev != 3 || len(f.Claims) != 1 || f.Claims[0].Holder != "alice" {
		t.Fatalf("claims.json = %+v", f)
	}
	fresh, err := OpenClaims(dir)
	if err != nil {
		t.Fatal(err)
	}
	if h, live := fresh.Holder(p); h != "alice" || !live {
		t.Fatalf("a reopened store must see the file: %q, %v", h, live)
	}
	// A malformed file is an error, not a silently empty store.
	if err := os.WriteFile(filepath.Join(dir, ClaimsFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenClaims(dir); err == nil || !strings.Contains(err.Error(), "parsing") {
		t.Fatalf("malformed claims.json err = %v, want a parsing error", err)
	}
	// A write through a store whose file went bad refuses (and recovers
	// once the file parses again).
	if _, err := a.Claim("alice", []string{filepath.Join(wd, "cas3.go")}, 0); err == nil || !strings.Contains(err.Error(), "parsing") {
		t.Fatalf("writing over a malformed file err = %v", err)
	}
}

func TestClaimsCovers(t *testing.T) {
	sep := string(filepath.Separator)
	cases := []struct {
		claim, path string
		want        bool
	}{
		{"/w/pkg", "/w/pkg", true},
		{"/w/pkg", "/w/pkg/sub/x.go", true},
		{"/w/pkg", "/w/pkg2", false},
		{"/w/pkg", "/w", false},
		{"/w/pkg/", "/w/pkg/x.go", true},
		{sep, "/w/x.go", true},
		{"/w/PKG", "/w/pkg", false},
	}
	for _, c := range cases {
		if got := Covers(c.claim, filepath.Clean(c.path)); got != c.want {
			t.Errorf("Covers(%q, %q) = %v, want %v", c.claim, c.path, got, c.want)
		}
	}
	// Windows-style roots are not our concern here; a claim on the volume
	// root (ending with the separator) covers everything below it.
	root := string(filepath.Separator)
	if !Covers(root, root+"w"+sep+"x.go") {
		t.Fatalf("a claim on %q must cover everything", root)
	}
}

// Closing an agent releases its claims (and only its); the release is on
// disk, and the store is the fleet's, opened once.
func TestFleetCloseReleasesClaims(t *testing.T) {
	f, _, _ := newTestFleet(t, 6)
	home, _ := f.Build(AgentSpec{Name: "dev"})
	if _, err := f.Spawn(AgentSpec{Name: "dev", Role: "developer", Workspace: "/host/ws", Home: true}, home, ""); err != nil {
		t.Fatal(err)
	}
	rv, _ := f.Build(AgentSpec{Name: "reviewer"})
	if _, err := f.Spawn(AgentSpec{Name: "reviewer", Role: "reviewer", Workspace: "/wt/rv", SpawnedBy: "dev"}, rv, ""); err != nil {
		t.Fatal(err)
	}
	claims := f.Claims()
	if claims == nil {
		t.Fatal("Claims() must open the Room's store")
	}
	if f.Claims() != claims {
		t.Fatal("Claims() must hand out the same store")
	}
	wd, _ := os.Getwd()
	shared := filepath.Join(wd, "shared")
	x, y := filepath.Join(shared, "x.go"), filepath.Join(shared, "y.go")
	if _, err := claims.Claim("reviewer", []string{x}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := claims.Claim("dev", []string{y}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Close("reviewer", "dev", false); err != nil {
		t.Fatal(err)
	}
	if h, live := claims.Holder(x); h != "" || live {
		t.Fatalf("closing an agent must release its claims; %s is held by %q", x, h)
	}
	if h, live := claims.Holder(y); h != "dev" || !live {
		t.Fatalf("the other agent's claim must survive: %q, %v", h, live)
	}
	reopened, err := OpenClaims(f.roomDir)
	if err != nil {
		t.Fatal(err)
	}
	if h, live := reopened.Holder(x); h != "" || live {
		t.Fatalf("the release must be on disk; %s is held by %q", x, h)
	}
	// The Room host leaving with its last worker releases (nothing) too.
	if _, err := f.Close("dev", Human, true); err == nil {
		t.Fatal("the home agent cannot be closed")
	}

	// A fleet without a Room dir has no store; a malformed claims.json gives
	// none either (and Close still works).
	if (&Fleet{}).Claims() != nil {
		t.Fatal("a fleet without a Room dir must have no claims store")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ClaimsFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := NewFleet(FleetConfig{HostWorkspace: "/host/ws", RoomDir: dir, Build: fakeBuild(map[string]*fakeRunner{}, map[string]bool{})})
	if err != nil {
		t.Fatal(err)
	}
	if g.Claims() != nil {
		t.Fatal("a malformed claims.json must yield no store")
	}
	gh, _ := g.Build(AgentSpec{Name: "dev"})
	if _, err := g.Spawn(AgentSpec{Name: "dev", Workspace: "/host/ws", Home: true}, gh, ""); err != nil {
		t.Fatal(err)
	}
	gr, _ := g.Build(AgentSpec{Name: "reviewer"})
	if _, err := g.Spawn(AgentSpec{Name: "reviewer", Workspace: "/wt/rv"}, gr, ""); err != nil {
		t.Fatal(err)
	}
	if pending, err := g.Close("reviewer", Human, false); err != nil || pending {
		t.Fatalf("Close with a malformed claims file: pending=%v err=%v", pending, err)
	}
}
