package a2a

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestClassifyRPCError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		trip bool
	}{
		{"nil", nil, false},
		{"ctx canceled", context.Canceled, false},
		{"ctx deadline", context.DeadlineExceeded, false},
		{"jsonrpc app error", &JSONRPCError{Code: -32000, Message: "task not found"}, false},
		{"local marshal", fmt.Errorf("a2a send: marshal params: boom"), false},
		{"local decode", fmt.Errorf("a2a send: decode: bad json"), false},
		{"result unmarshal", fmt.Errorf("a2a send: unmarshal result: bad json"), false},
		{"transport", errors.New("connection refused"), true},
		{"http status", fmt.Errorf("a2a send: HTTP 503: unavailable"), true},
	}
	for _, tc := range cases {
		if got := classifyRPCError(tc.err); got != tc.trip {
			t.Errorf("%s: classifyRPCError=%v want %v", tc.name, got, tc.trip)
		}
	}
}
