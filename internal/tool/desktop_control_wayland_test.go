package tool

import (
	"strings"
	"testing"
)

func TestWindowTitleMatches(t *testing.T) {
	cases := []struct {
		title, needle string
		want          bool
	}{
		{"Visual Studio Code — main.go", "code", true},
		{"Terminal — zsh", "ZSH", true},
		{"Safari", "saf", true},
		{"Safari", "firefox", false},
		{"Anything", "", false},
		{"Anything", "   ", false},
	}
	for _, c := range cases {
		if got := windowTitleMatches(c.title, c.needle); got != c.want {
			t.Errorf("windowTitleMatches(%q, %q) = %v, want %v", c.title, c.needle, got, c.want)
		}
	}
}

func TestYdoMoveArgs(t *testing.T) {
	got := ydoMoveArgs(100, 200)
	want := []string{"ydotool", "move", "-a", "100", "200"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("ydoMoveArgs = %v, want %v", got, want)
	}
}

func TestYdoModifierKeyArgs(t *testing.T) {
	cases := map[string]string{
		"ctrl":  "ydotool key 29:1",
		"alt":   "ydotool key 56:1",
		"shift": "ydotool key 42:1",
		"cmd":   "ydotool key 125:1",
	}
	for mod, wantPress := range cases {
		press, release, ok := ydoModifierKeyArgs(mod)
		if !ok {
			t.Fatalf("modifier %q: expected mapping", mod)
		}
		if strings.Join(press, " ") != wantPress {
			t.Errorf("mod %q press = %v, want %q", mod, press, wantPress)
		}

		wantRel := strings.Replace(wantPress, ":1", ":0", 1)
		if strings.Join(release, " ") != wantRel {
			t.Errorf("mod %q release = %v, want %q", mod, release, wantRel)
		}
	}

	if _, _, ok := ydoModifierKeyArgs("fn"); ok {
		t.Fatal("fn should have no ydotool mapping")
	}
}

func TestXdModifierName(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"cmd", "super", true},
		{"ctrl", "ctrl", true},
		{"alt", "alt", true},
		{"shift", "shift", true},
		{"super", "super", true},
		{"fn", "", false},
		{"meta", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		got, ok := xdModifierName(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("xdModifierName(%q) = (%q, %v), want (%q, %v)", c.in, got, ok, c.want, c.ok)
		}
	}
}
