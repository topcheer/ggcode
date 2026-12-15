package provider

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The shapes of the ids the DevEco Code CLI sends: a prefix, twelve hex digits
// that stamp the time, and fourteen characters of base62.
var (
	devEcoSessionIDPattern = regexp.MustCompile(`^ses_[0-9a-f]{12}[0-9A-Za-z]{14}$`)
	devEcoRequestIDPattern = regexp.MustCompile(`^msg_[0-9a-f]{12}[0-9A-Za-z]{14}$`)
	// Chat-Id is a UUID with its dashes taken out.
	devEcoChatIDPattern = regexp.MustCompile(`^[0-9a-f]{12}4[0-9a-f]{3}[89ab][0-9a-f]{15}$`)
)

func TestDevEcoIDsLookLikeTheCLIs(t *testing.T) {
	zeros := strings.NewReader(strings.Repeat("\x00", 14))
	stamp := time.UnixMilli(1_797_224_286_123)

	// A message counts up from the time it was made, a session counts down, and
	// each keeps a fixed mark in its lowest bits.
	ses, err := devEcoSessionID(stamp, zeros)
	if err != nil {
		t.Fatalf("devEcoSessionID: %v", err)
	}
	if want := "ses_d8d15b854ffe" + strings.Repeat("0", 14); ses != want {
		t.Errorf("session id = %q, want %q", ses, want)
	}
	zeros.Reset(strings.Repeat("\x00", 14))
	req, err := devEcoRequestID(stamp, zeros)
	if err != nil {
		t.Fatalf("devEcoRequestID: %v", err)
	}
	if want := "msg_272ea47ab001" + strings.Repeat("0", 14); req != want {
		t.Errorf("request id = %q, want %q", req, want)
	}

	// With real randomness the shape holds and no two ids are alike.
	earlier, err := devEcoSessionID(time.UnixMilli(1_797_224_286_000), nil)
	if err != nil {
		t.Fatalf("devEcoSessionID: %v", err)
	}
	later, err := devEcoSessionID(time.UnixMilli(1_797_224_287_000), nil)
	if err != nil {
		t.Fatalf("devEcoSessionID: %v", err)
	}
	if !devEcoSessionIDPattern.MatchString(earlier) || !devEcoSessionIDPattern.MatchString(later) {
		t.Fatalf("session ids = %q, %q; want the CLI's shape", earlier, later)
	}
	if earlier[4:16] <= later[4:16] {
		t.Errorf("a session made later (%q) does not sort before an earlier one (%q)", later, earlier)
	}
	first, err := devEcoRequestID(time.Now(), nil)
	if err != nil {
		t.Fatalf("devEcoRequestID: %v", err)
	}
	second, err := devEcoRequestID(time.Now(), nil)
	if err != nil {
		t.Fatalf("devEcoRequestID: %v", err)
	}
	if !devEcoRequestIDPattern.MatchString(first) || first == second {
		t.Errorf("request ids = %q, %q; want two of the CLI's shape", first, second)
	}
	if _, err := devEcoRequestID(time.Now(), strings.NewReader("short")); err == nil {
		t.Error("a randomness source that runs dry must be reported, not papered over")
	}
	chatID := newDevEcoChatID()
	if !devEcoChatIDPattern.MatchString(chatID) || chatID == newDevEcoChatID() {
		t.Errorf("Chat-Id = %q; want a fresh UUID without dashes", chatID)
	}
}

func TestDevEcoRemoteKey(t *testing.T) {
	cases := map[string]string{
		"https://github.com/topcheer/ggcode.git":   "github.com/topcheer/ggcode",
		"https://github.com/topcheer/ggcode":       "github.com/topcheer/ggcode",
		"https://GitHub.com/topcheer/ggcode.git/":  "github.com/topcheer/ggcode",
		"git@github.com:topcheer/ggcode.git":       "github.com/topcheer/ggcode",
		"ssh://git@github.com/topcheer/ggcode.git": "github.com/topcheer/ggcode",
		"https://gitee.com/Group/Repo.git":         "gitee.com/Group/Repo",
		"":                                         "",
		"   ":                                      "",
		"/Volumes/new/ggai":                        "",
		"file:///Volumes/new/ggai/ggcode":          "",
	}
	for remote, want := range cases {
		if got := devEcoRemoteKey(remote); got != want {
			t.Errorf("devEcoRemoteKey(%q) = %q, want %q", remote, got, want)
		}
	}
}

func TestDevEcoProjectIDFollowsTheCLI(t *testing.T) {
	// The ids the CLI itself logged for these two directories.
	origin := func(string) (string, bool) { return "https://github.com/topcheer/ggcode.git", true }
	if got := devEcoProjectID("/Volumes/new/ggai/ggcode", origin); got != "aa5dff25d315c87639ae27fb63ee70045fb9870a" {
		t.Errorf("project id of a repository with an origin = %q, want the CLI's", got)
	}
	none := func(string) (string, bool) { return "", false }
	if got := devEcoProjectID("/Volumes/new/ggai", none); got != "72a54cd612c4f293fda379ffd5d36bc2bcdadff5" {
		t.Errorf("project id of a plain directory = %q, want the CLI's", got)
	}
}

func TestDevEcoOriginURLReadsGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	run("init", "-q")
	if _, ok := devEcoOriginURL(repo); ok {
		t.Fatal("a repository without a remote reports one")
	}
	run("remote", "add", "origin", "git@github.com:topcheer/ggcode.git")
	remote, ok := devEcoOriginURL(repo)
	if !ok || remote != "git@github.com:topcheer/ggcode.git" {
		t.Fatalf("origin = %q, %v; want the configured one", remote, ok)
	}
	nested := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, ok := devEcoOriginURL(nested); !ok {
		t.Error("a directory inside the repository does not see its remote")
	}
	if _, ok := devEcoOriginURL(t.TempDir()); ok {
		t.Error("a directory outside any repository reports a remote")
	}
}
