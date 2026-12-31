package cron

import (
	"sync"
	"testing"
	"time"
)

func TestParseField_OutOfRangeRejected(t *testing.T) {
	tests := []struct {
		part    string
		min, mx int
	}{
		{"60/5", 0, 23},
		{"13-20", 1, 12},
		{"0-70", 0, 59},
		{"24-2/2", 0, 23},
	}
	for _, tt := range tests {
		if err := parseFieldPart(tt.part, tt.min, tt.mx, map[int]bool{}); err == nil {
			t.Errorf("parseFieldPart(%q) expected out-of-range error, got nil", tt.part)
		}
	}
}

func TestParseField_Comma(t *testing.T) {
	cf, err := parseField("1,15", 0, 59)
	if err != nil {
		t.Fatalf("parseField error: %v", err)
	}
	if !cf.values[1] || !cf.values[15] {
		t.Error("expected values 1 and 15")
	}
}

func TestParseField_Range(t *testing.T) {
	cf, err := parseField("1-5", 0, 59)
	if err != nil {
		t.Fatalf("parseField error: %v", err)
	}
	for i := 1; i <= 5; i++ {
		if !cf.values[i] {
			t.Errorf("expected value %d", i)
		}
	}
}

func TestParseField_Step(t *testing.T) {
	cf, err := parseField("*/15", 0, 59)
	if err != nil {
		t.Fatalf("parseField error: %v", err)
	}
	if !cf.values[0] || !cf.values[15] || !cf.values[30] || !cf.values[45] {
		t.Error("expected values 0,15,30,45")
	}
}

func TestParseField_RangeStep(t *testing.T) {
	cf, err := parseField("10-20/5", 0, 59)
	if err != nil {
		t.Fatalf("parseField error: %v", err)
	}
	if !cf.values[10] || !cf.values[15] || !cf.values[20] {
		t.Error("expected values 10,15,20")
	}
}

func TestParseField_Star(t *testing.T) {
	cf, err := parseField("*", 0, 59)
	if err != nil {
		t.Fatalf("parseField error: %v", err)
	}
	if len(cf.values) != 60 {
		t.Errorf("expected 60 values, got %d", len(cf.values))
	}
}

func TestParseField_InvalidRange(t *testing.T) {
	_, err := parseField("70", 0, 59)
	if err == nil {
		t.Error("expected error for out of range")
	}
}

func TestParseField_InvalidValue(t *testing.T) {
	_, err := parseField("abc", 0, 59)
	if err == nil {
		t.Error("expected error for invalid value")
	}
}
func TestNextTime_AllFields(t *testing.T) {
	now := time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC)
	next, err := NextTime("* * * * *", now)
	if err != nil {
		t.Fatalf("NextTime error: %v", err)
	}
	if next.Minute() != 1 {
		t.Errorf("expected minute 1, got %d", next.Minute())
	}
}

func TestNextTime_SpecificMinute(t *testing.T) {
	now := time.Date(2024, 1, 1, 12, 30, 0, 0, time.UTC)
	next, err := NextTime("0 * * * *", now)
	if err != nil {
		t.Fatalf("NextTime error: %v", err)
	}
	if next.Minute() != 0 {
		t.Errorf("expected minute 0, got %d", next.Minute())
	}
}

// SetEnqueue(nil) means "keep the current enqueue", never "clear it": a
// scheduler built with a real enqueue keeps delivering through it, and one
// built without (tui2, before its shell exists) keeps parking emissions
// until a real enqueue is installed (#6229).
func TestSchedulerSetEnqueueNilKeepsCurrentEnqueue(t *testing.T) {
	tests := []struct {
		name      string
		withQueue bool
	}{
		{"NilAtConstructionStaysParked", false},
		{"InstalledAtConstructionStillDelivers", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var mu sync.Mutex
			var delivered []emitRecord
			record := func(prompt string, queueIfBusy bool) {
				mu.Lock()
				delivered = append(delivered, emitRecord{prompt: prompt, queueIfBusy: queueIfBusy})
				mu.Unlock()
			}
			got := func() []emitRecord {
				mu.Lock()
				defer mu.Unlock()
				return append([]emitRecord(nil), delivered...)
			}
			var s *Scheduler
			if tt.withQueue {
				s = NewScheduler(record, "")
			} else {
				s = NewScheduler(nil, "")
			}
			t.Cleanup(s.Shutdown)

			s.SetEnqueue(nil)
			s.Emit("probe", true)

			if tt.withQueue {
				if d := got(); len(d) != 1 || d[0].prompt != "probe" || !d[0].queueIfBusy {
					t.Fatalf("deliveries after SetEnqueue(nil) = %+v, want the Emit to keep reaching the enqueue built in at construction", d)
				}
				if n := parked(s); n != 0 {
					t.Fatalf("parked emissions = %d, want none while an enqueue is installed", n)
				}
				return
			}
			if d := got(); len(d) != 0 {
				t.Fatalf("deliveries after SetEnqueue(nil) = %+v, want none: a nil fn must not invent an enqueue", d)
			}
			if n := parked(s); n != 1 {
				t.Fatalf("parked emissions after SetEnqueue(nil) = %d, want the Emit still waiting for a real enqueue", n)
			}
			s.SetEnqueue(record)
			if d := got(); len(d) != 1 || d[0].prompt != "probe" || !d[0].queueIfBusy {
				t.Fatalf("deliveries after the real SetEnqueue = %+v, want the parked Emit flushed once with its queue_if_busy flag", d)
			}
		})
	}
}

// Shutdown is idempotent and final: the first call stops the patrol loop and
// the timers and drops every job, and a second call (t.Cleanup after an
// explicit Shutdown) must not close the already-closed stop channel.
func TestSchedulerShutdownIdempotentClearsState(t *testing.T) {
	s := NewScheduler(nil, "")
	if _, err := s.Create("*/5 * * * *", "check ci", true, false); err != nil {
		t.Fatal(err)
	}
	if jobs := s.List(); len(jobs) != 1 {
		t.Fatalf("jobs before Shutdown = %+v, want the one recurring job", jobs)
	}

	s.Shutdown()
	if jobs := s.List(); len(jobs) != 0 {
		t.Fatalf("jobs after Shutdown = %+v, want none", jobs)
	}
	s.Shutdown()
	if jobs := s.List(); len(jobs) != 0 {
		t.Fatalf("jobs after a second Shutdown = %+v, want none", jobs)
	}
}
