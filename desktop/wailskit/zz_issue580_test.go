package wailskit

import (
	"testing"
)

func TestIssue580_Bug6_OverflowNoticeSeqPositioning(t *testing.T) {
	ls := NewLogStream(10)
	ls.Enable(true)

	for i := 0; i < 5010; i++ {
		ls.Write("test", "entry")
	}

	entries := ls.Drain()
	if len(entries) == 0 {
		t.Fatal("expected entries after overflow, got none")
	}

	if entries[0].Category != "logstream" {
		t.Errorf("expected overflow notice first, got category %q", entries[0].Category)
	}

	overflowSeq := entries[0].Seq
	if len(entries) < 2 {
		t.Fatal("expected at least 2 entries (notice + one retained)")
	}
	firstRetainedSeq := entries[1].Seq

	if overflowSeq >= firstRetainedSeq {
		t.Errorf("overflow notice Seq %d should be less than first retained Seq %d",
			overflowSeq, firstRetainedSeq)
	}

	t.Logf("overflow notice Seq=%d, first retained Seq=%d (positioning correct)",
		overflowSeq, firstRetainedSeq)
}

func TestIssue580_Bug4_ListCronJobsNilScheduler(t *testing.T) {
	cb := &ChatBridge{}

	jobs, err := cb.ListCronJobs()
	if err == nil {
		t.Error("ListCronJobs should return error when scheduler is nil, got nil")
	}
	if jobs != nil {
		t.Error("ListCronJobs should return nil jobs slice when scheduler is nil")
	}

	expectedErr := "cron scheduler not available"
	if err != nil && err.Error() != expectedErr {
		t.Errorf("expected error %q, got %q", expectedErr, err.Error())
	}

	t.Logf("ListCronJobs correctly returns error for nil scheduler: %v", err)
}
