package permission

import (
	"encoding/json"
	"testing"
)

// The command from the maintainer's screenshot (v1.3.305): a VM test harness
// that deletes ONE session file below $HOME before starting the app under
// test. It stalled a bypass session on "Bypass mode approval" because the
// home-deletion rule's `(/.*)?` tail ran to the end of the command line.
const rmSingleHomeFileCommand = `tart exec deskora-tests sh -c 'cd ~/dd/Build/Products/Debug && rm -f "$HOME/Library/Containers/gg.ai.deskora.macos/Data/tmp/sc-session.txt"; ./DeskoraMac.app/Contents/MacOS/DeskoraMac --self-check="$HOME/Library/Containers/gg.ai.deskora.macos/Data/tmp/sc-session.txt" --self-check-register=http://192.168.64.1:8787 --self-check-session > /dev/null 2> ~/sc-session.err; echo "ended at $(date +%H:%M:%S)"'`

func TestRmSingleFileBelowHomeIsNotCritical(t *testing.T) {
	d := NewDangerousDetector()
	for _, cmd := range []string{
		rmSingleHomeFileCommand,
		`rm -f "$HOME/Library/Containers/gg.ai.deskora.macos/Data/tmp/sc-session.txt"`,
		`rm -f $HOME/Library/Caches/com.apple.Safari/Cache.db`,
		`rm -f ~/Library/Logs/x.log`,
		`rm $HOME/notes.txt`,
		`rm -f "$HOME/Library/Application Support/app/lock" && echo done`,
		`find . -name x -delete; rm -f ~/Library/Caches/x`,
	} {
		if chk := d.Check(cmd); chk.Level >= DangerCritical {
			t.Errorf("rm of one file below home must not be Critical (false approval prompt in bypass): %q = %v (%s)", cmd, chk.Level, chk.Reason)
		}
	}
	// The forced form stays "dangerous" for the auto-approve layer; it is only
	// the critical floor that no longer fires.
	if chk := d.Check(`rm -f ~/Library/Logs/x.log`); chk.Level != DangerMedium {
		t.Fatalf(`rm -f below home keeps the medium "force rm" level, got %v (%s)`, chk.Level, chk.Reason)
	}
}

func TestRecursiveRmBelowHomeStaysCritical(t *testing.T) {
	d := NewDangerousDetector()
	for _, cmd := range []string{
		"rm -rf $HOME/projects",
		"rm -rf ~/projects",
		"rm -r $HOME/Library/Caches",
		"rm -Rf ~/a/b",
		"rm -f -r $HOME/x",
		"rm --recursive --force ~/x",
		"rm -rf $HOME/*",
		"rm -rf $HOME/",
		`rm -rf "$HOME"`,
		"rm -rf $HOME /tmp/x",
		"rm -rf ~ ./build",
		`sh -c 'rm -rf "$HOME/Library"'`,
		`sudo sh -c 'rm -rf ~/Library'`,
	} {
		if chk := d.Check(cmd); chk.Level < DangerCritical {
			t.Errorf("recursive rm at/below home must stay Critical: %q = %v", cmd, chk.Level)
		}
	}
}

func TestRmOfSensitiveHomeFileStaysCritical(t *testing.T) {
	d := NewDangerousDetector()
	for _, cmd := range []string{
		"rm -f ~/.zshrc",
		"rm ~/.ssh/id_rsa",
		`rm -f "$HOME/.gitconfig"`,
		"rm -f $HOME/.env",
		"rm -f ${HOME}/.aws/credentials",
		"rm -f ~/.ssh/*",
		`cd ~ && rm -f ~/.ssh/authorized_keys`,
		`sh -c "cd ~; rm -f ~/.npmrc"`,
		"sudo -u root rm -f ~/.ssh/id_rsa",
		"sudo -n rm -f ~/.ssh/id_rsa",
		"nice -n 5 rm -f ~/.zshrc",
		`rm -f -- "$HOME/.netrc"`,
	} {
		if chk := d.Check(cmd); chk.Level < DangerCritical {
			t.Errorf("rm of a sensitive home file must stay Critical (bypass floor): %q = %v", cmd, chk.Level)
		}
	}
}

func TestRmSensitiveHomeFileRuleScope(t *testing.T) {
	d := NewDangerousDetector()
	for _, cmd := range []string{
		// Prose that mentions the shape is not a command.
		`git commit -m "rm ~/.zshrc to reset the shell"`,
		`echo "rm -f ~/.ssh/id_rsa"`,
		// Relative and absolute spellings were never covered by the home rules.
		"rm -f .env",
		"rm -f project/.env",
		"rm -f /Users/someone/.zshrc",
		// Ordinary files below home.
		"rm -f ~/Documents/notes.txt",
		"rm -f ~/.config/app/cache.log",
	} {
		if chk := d.Check(cmd); chk.Level >= DangerCritical {
			t.Errorf("must not be Critical: %q = %v (%s)", cmd, chk.Level, chk.Reason)
		}
	}
}

// The rule the user actually hits: the policy decision in bypass mode.
func TestBypassPolicySingleHomeFileRmIsAllowed(t *testing.T) {
	policy := NewConfigPolicyWithMode(map[string]Decision{"run_command": Allow}, []string{t.TempDir()}, BypassMode)
	check := func(cmd string) Decision {
		t.Helper()
		d, err := policy.Check("run_command", runCommandInput(t, cmd))
		if err != nil {
			t.Fatalf("Check(%q): %v", cmd, err)
		}
		return d
	}
	if d := check(rmSingleHomeFileCommand); d != Allow {
		t.Fatalf("bypass: rm of one file below $HOME must be Allow, got %v", d)
	}
	for _, cmd := range []string{"rm -rf ~/projects", "rm -f ~/.zshrc", "rm -rf $HOME"} {
		if d := check(cmd); d != Ask {
			t.Errorf("bypass: %q must still be Ask, got %v", cmd, d)
		}
	}
}

func runCommandInput(t *testing.T, cmd string) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(map[string]string{"command": cmd})
	if err != nil {
		t.Fatal(err)
	}
	return b
}
