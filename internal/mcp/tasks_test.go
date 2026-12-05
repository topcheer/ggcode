package mcp

import (
	"encoding/json"
	"testing"
	"time"
)

func TestIsTaskEnvelope(t *testing.T) {
	yes := []string{
		`{"resultType":"task","taskId":"t1","status":"working"}`,
		`{"taskId":"t1","status":"completed","resultType":"task"}`,
	}
	for _, s := range yes {
		if !isTaskEnvelope(json.RawMessage(s)) {
			t.Errorf("expected task envelope: %s", s)
		}
	}
	no := []string{
		`{"content":[{"type":"text","text":"ok"}]}`,
		`{"resultType":"complete","content":[]}`,
		`{"taskId":"t1","status":"working"}`,
		`{}`,
		`not json`,
	}
	for _, s := range no {
		if isTaskEnvelope(json.RawMessage(s)) {
			t.Errorf("unexpected task envelope: %s", s)
		}
	}
}

func TestTaskPollIntervalClamp(t *testing.T) {
	cases := []struct {
		hint int64
		want time.Duration
	}{
		{0, taskPollDefault},
		{50, taskPollMin},
		{2500, 2500 * time.Millisecond},
		{60000, taskPollMax},
		{-100, taskPollDefault},
	}
	var task Task
	for _, c := range cases {
		task.PollInterval = c.hint
		if got := task.pollInterval(); got != c.want {
			t.Errorf("hint=%d: got %v want %v", c.hint, got, c.want)
		}
	}
}
