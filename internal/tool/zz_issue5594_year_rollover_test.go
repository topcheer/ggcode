package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/cron"
)

// 2026-12-01: the #5594 past-date check evaluated explicit day+month only in
// the current year, so "0 0 1 1 *" (Jan 1) written on Dec 1 - a fire 31 days
// out - was rejected as "334 days ago". That broke main CI and the #5673
// regression test on the first of December. A next-year fire within the
// far-future horizon is a legitimate upcoming fire, not a stale date.
func TestIssue5594NextYearDateWithinHorizonIsNotPast(t *testing.T) {
	// Pin "now" to Dec 1 so the test does not itself depend on the wall clock.
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.Local)
	if msg, past := oneShotPastDateRejection("0 0 1 1 *", now); past {
		t.Fatalf("Jan 1 from Dec 1 fires in 31 days - must not be rejected, got: %s", msg)
	}
	// Realistic shape of the #5673 test (next month's day 1): same verdict.
	if msg, past := oneShotPastDateRejection(fmt.Sprintf("0 0 1 %d *", int(now.AddDate(0, 1, 0).Month())), now); past {
		t.Fatalf("next-month expression must not be rejected: %s", msg)
	}
}

func TestIssue5594StaleDateBeyondHorizonStillRejected(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.Local)
	// Feb 1 written on Dec 1: this year's Feb 1 is long past and next year's
	// is ~62 days out - within the horizon, so still legal ...
	if msg, past := oneShotPastDateRejection("0 0 1 2 *", now); past {
		t.Fatalf("Feb 1 from Dec 1 fires in ~62 days - must not be rejected, got: %s", msg)
	}
	// ... but a date whose next occurrence is beyond the horizon is the
	// ~1-year silent roll the check exists for.
	late := time.Date(2026, 12, 1, 10, 0, 0, 0, time.Local)
	if msg, past := oneShotPastDateRejection("0 0 1 11 *", late); !past {
		t.Fatal("Nov 1 written on Dec 1 rolls ~11 months forward - must be rejected as a stale date")
	} else if msg == "" {
		t.Fatal("rejection must carry a message")
	}
	// Earlier today is still rejected unconditionally (next-year fire ~365 days).
	if msg, past := oneShotPastDateRejection("0 9 1 12 *", late); !past || msg == "" {
		t.Fatalf("09:00 on Dec 1 written at 10:00 must be rejected as earlier today, got past=%v msg=%q", past, msg)
	}
}

// End-to-end through the tool: the #5673 shape creates fine on Dec 1.
func TestIssue5594CronCreateNextMonthOneShotSucceeds(t *testing.T) {
	s := cron.NewScheduler(nil, "")
	defer s.Shutdown()
	next := time.Now().AddDate(0, 1, 0)
	expr := fmt.Sprintf("0 0 1 %d *", int(next.Month()))
	res, err := CronCreateTool{Scheduler: s}.Execute(context.Background(),
		json.RawMessage(fmt.Sprintf(`{"cron":%q,"prompt":"x","recurring":false}`, expr)))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("create failed: %s", res.Content)
	}
}
