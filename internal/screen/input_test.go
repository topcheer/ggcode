package screen

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeInput struct {
	name  string
	posts []Event
	fail  error
}

func (f *fakeInput) Name() string { return f.name }

func (f *fakeInput) Post(e Event) error {
	f.posts = append(f.posts, e)
	if f.fail != nil {
		return f.fail
	}
	return nil
}

func TestPostAll(t *testing.T) {
	m := testMapping()
	held := &HeldState{}
	evs, err := PlanEvents(Command{Verb: "click", X: 10, Y: 10}, m, held)
	if err != nil {
		t.Fatal(err)
	}
	be := &fakeInput{}
	if err := PostAll(context.Background(), be, evs); err != nil {
		t.Fatalf("PostAll: %v", err)
	}
	if len(be.posts) != len(evs) {
		t.Errorf("posted: got %d events want %d", len(be.posts), len(evs))
	}
	if be.posts[1].Kind != EventMouseDown || be.posts[2].Kind != EventMouseUp {
		t.Errorf("post order: got %s", DescribeEvents(be.posts))
	}

	// Sleep events wait without reaching the backend.
	slept := []Event{{Kind: EventSleep, MS: 30}, {Kind: EventKeyDown, Key: "a"}}
	be = &fakeInput{}
	start := time.Now()
	if err := PostAll(context.Background(), be, slept); err != nil {
		t.Fatalf("sleep PostAll: %v", err)
	}
	if waited := time.Since(start); waited < 25*time.Millisecond {
		t.Errorf("sleep wait: got %v want >= 25ms", waited)
	}
	if len(be.posts) != 1 || be.posts[0].Kind != EventKeyDown {
		t.Errorf("sleep posts: got %s want one key_down", DescribeEvents(be.posts))
	}

	// Backend error stops the run.
	boom := errors.New("post failed")
	be = &fakeInput{fail: boom}
	if err := PostAll(context.Background(), be, evs); !errors.Is(err, boom) {
		t.Errorf("backend failure: got %v want %v", err, boom)
	}
	if len(be.posts) != 1 {
		t.Errorf("stop on error: got %d posts want 1", len(be.posts))
	}

	// Cancelled context stops before posting and ends sleeps early.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	be = &fakeInput{}
	if err := PostAll(ctx, be, evs); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: got %v want context.Canceled", err)
	}
	if len(be.posts) != 0 {
		t.Errorf("cancelled posts: got %d want 0", len(be.posts))
	}
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	start = time.Now()
	if err := PostAll(ctx, &fakeInput{}, []Event{{Kind: EventSleep, MS: 5000}}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled sleep: got %v want context.Canceled", err)
	}
	if waited := time.Since(start); waited > time.Second {
		t.Errorf("cancelled sleep waited %v want immediate", waited)
	}
}
