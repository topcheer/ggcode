// fire regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/cron"
)

// ---- from zz_issue2792_test.go ----

func TestIssue2792_LaterSegmentFlagsDoNotMisfire(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("diagnoseShellCompat is BSD/macOS-only")
	}
	cases := []struct {
		name string
		cmd  string
	}{
		{

			name: "curl -P after grep does not fire the grep -P arm",
			cmd:  "grep -q error app.log | curl -P 0 ftp://example.com",
		},
		{

			name: "find -print after grep does not fire the grep -P arm",
			cmd:  "grep -q TODO file && find . -name '*.log' -print",
		},
		{

			name: "sort -f after readlink does not fire the readlink -f arm",
			cmd:  "readlink link | sort -f",
		},
		{
			name: "curl -D after date does not fire the date -d arm",
			cmd:  "date +%s | curl -D headers.txt https://example.com",
		},
		{
			name: "tail -c after stat does not fire the stat -c arm",
			cmd:  "stat file | tail -c 20",
		},
	}
	for _, tc := range cases {
		if got := diagnoseShellCompat(tc.cmd, "", "some failure output"); got != "" {
			t.Errorf("#2792 %s: misfired with %q", tc.name, got)
		}
	}
}

func TestIssue2792_GenuineFlagsStillFire(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("diagnoseShellCompat is BSD/macOS-only")
	}
	cases := []struct {
		name string
		cmd  string
		want string
	}{
		{
			name: "grep -P as first segment fires",
			cmd:  `grep -P '\d+' file`,
			want: "grep -P (PCRE) is GNU-only",
		},
		{
			name: "grep -P mid-pipeline fires (segment anchoring also fixes the old whole-command-prefix blind spot)",
			cmd:  "cat big.log | grep -P 'err\\d+' | head -5",
			want: "grep -P (PCRE) is GNU-only",
		},
		{
			name: "readlink -f fires",
			cmd:  "readlink -f /usr/local/bin/python3",
			want: "readlink -f is GNU-only",
		},
		{
			name: "readlink --canonicalize fires",
			cmd:  "readlink --canonicalize link",
			want: "readlink -f is GNU-only",
		},
		{
			name: "date -d fires",
			cmd:  "date -d 'yesterday' +%Y-%m-%d",
			want: "date -d is GNU-only",
		},
		{
			name: "stat -c fires",
			cmd:  "stat -c '%s' file.txt",
			want: "stat -c is GNU-only",
		},
		{
			name: "stat --format fires",
			cmd:  "stat --format '%s' file.txt",
			want: "stat -c is GNU-only",
		},
	}
	for _, tc := range cases {
		got := diagnoseShellCompat(tc.cmd, "", "")
		if got == "" {
			t.Errorf("#2792 %s: genuine GNU flag no longer fires", tc.name)
		}
	}
}

// ---- from zz_issue4049_test.go ----

func TestIssue4049PausedNextFireRendering(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()

	create := CronCreateTool{Scheduler: s}
	var first, second struct{ ID string }
	res, err := create.Execute(context.Background(), json.RawMessage(`{"cron":"0 9 * * *","prompt":"morning report","recurring":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(res.Content), &first); err != nil {
		t.Fatalf("parse create result %q: %v", res.Content, err)
	}
	res, err = create.Execute(context.Background(), json.RawMessage(`{"cron":"30 10 * * *","prompt":"second","recurring":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(res.Content), &second); err != nil {
		t.Fatalf("parse create result %q: %v", res.Content, err)
	}
	if err := s.Pause(first.ID); err != nil {
		t.Fatal(err)
	}

	list := CronListTool{Scheduler: s}
	res, err = list.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Content, "0001-01-01") {
		t.Fatalf("CronList must not render the zero-time fake timestamp, got: %s", res.Content)
	}
	if !strings.Contains(res.Content, first.ID+" [paused, recurring, skip-if-busy] 0 9 * * * next=none (paused)") {
		t.Fatalf("paused job must render next=none (paused), got: %s", res.Content)
	}
	if !strings.Contains(res.Content, second.ID) || !strings.Contains(res.Content, "next=2") {

		t.Fatalf("active job must keep its RFC3339 next fire, got: %s", res.Content)
	}

	get := CronGetTool{Scheduler: s}
	res, err = get.Execute(context.Background(), json.RawMessage(`{"jobId":"`+first.ID+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Content, "0001-01-01") {
		t.Fatalf("CronGet must not render the zero-time fake timestamp, got: %s", res.Content)
	}
	if !strings.Contains(res.Content, "Next fire:   none (paused)") {
		t.Fatalf("paused job detail must render 'Next fire:   none (paused)', got: %s", res.Content)
	}

	res, err = get.Execute(context.Background(), json.RawMessage(`{"jobId":"`+second.ID+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "Next fire:   2") {
		t.Fatalf("active job detail must keep its RFC3339 next fire, got: %s", res.Content)
	}
}
