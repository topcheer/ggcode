package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIssue556HardcodedPathURLRouteExempt(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "net/http HandleFunc",
			src:  "package main\n\nimport \"net/http\"\n\nfunc routes() {\n\thttp.HandleFunc(\"/home/dashboard\", handler)\n}\n",
		},
		{
			name: "gin router group",
			src:  "package main\n\nfunc routes(r *gin.Engine) {\n\tr.GET(\"/home/dashboard\", handler)\n}\n",
		},
		{
			name: "echo group",
			src:  "package main\n\nfunc routes(g *echo.Group) {\n\tg.POST(\"/home/login\", handler)\n}\n",
		},
		{
			name: "mux Handle",
			src:  "package main\n\nfunc routes(m *http.ServeMux) {\n\tm.Handle(\"/home/settings\", h)\n}\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkHardcodedPaths("app.go", "", tc.src)
			for _, w := range got {
				if strings.Contains(w, "home path") {
					t.Fatalf("URL route literal falsely flagged as machine-specific home path:\nsource: %s\nwarning: %s", tc.src, w)
				}
			}
		})
	}
}

func TestIssue556HardcodedPathCommentExempt(t *testing.T) {
	src := "package main\n\n// Deploy copies the binary to /home/deployer/bin/app on the server.\nfunc f() {}\n"
	if got := checkHardcodedPaths("app.go", "", src); len(got) != 0 {
		t.Fatalf("path in comment flagged: %v", got)
	}
}

func TestIssue556HardcodedPathRealPathStillReported(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "os.Open linux home",
			src:  "package main\n\nfunc f() {\n\tf, _ := os.Open(\"/home/devuser/notes.txt\")\n\t_ = f\n}\n",
			want: "Linux home path",
		},
		{
			name: "os.Open macos home",
			src:  "package main\n\nfunc f() {\n\tf, _ := os.Open(\"/Users/john/notes.txt\")\n\t_ = f\n}\n",
			want: "macOS home path",
		},
		{
			name: "http word inside path value does not exempt",
			src:  "package main\n\nfunc f() {\n\tf, _ := os.Open(\"/home/us/http-cache/file\")\n\t_ = f\n}\n",
			want: "Linux home path",
		},
		{
			name: "path used in struct literal, no route context",
			src:  "package main\n\nvar cfg = struct{ Dir string }{Dir: \"/root/svc/data\"}\n",
			want: "Linux root home path",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkHardcodedPaths("app.go", "", tc.src)
			found := false
			for _, w := range got {
				if strings.Contains(w, tc.want) {
					found = true
				}
			}
			if !found {
				t.Fatalf("real filesystem path NOT reported (want %q), warnings: %v", tc.want, got)
			}
		})
	}
}

func TestIssue556HardcodedPathDeltaStillWorks(t *testing.T) {
	old := "package main\n\nfunc f() {\n\tf, _ := os.Open(\"/home/dev/old.txt\")\n\t_ = f\n}\n"

	newC := "package main\n\nfunc f() {\n\tf, _ := os.Open(\"/home/dev/old.txt\")\n\tg, _ := os.Open(\"/home/dev/new.txt\")\n\t_, _ = f, g\n}\n"
	got := checkHardcodedPaths("app.go", old, newC)
	if len(got) == 0 {
		t.Fatal("newly introduced path not flagged in delta mode")
	}

	if got2 := checkHardcodedPaths("app.go", old, old); len(got2) != 0 {
		t.Fatalf("unchanged content flagged: %v", got2)
	}
}

func TestIssue556ExitCallCheckTombstone(t *testing.T) {

	data, err := os.ReadFile(filepath.Join("exit_call_check.go"))
	if err != nil {
		t.Skipf("cannot read exit_call_check.go: %v", err)
	}
	src := string(data)
	for _, marker := range []string{
		"isCmdPackage",
	} {
		if !strings.Contains(src, marker) {
			t.Fatalf("tombstone missing marker %q in exit_call_check.go", marker)
		}
	}
}
