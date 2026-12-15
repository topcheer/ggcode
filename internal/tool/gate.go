package tool

import (
	"context"
	"encoding/json"
)

// Gate is asked before a tool runs. A non-empty answer is the reason the
// call is refused; it is returned to the model in place of the tool's result.
type Gate func(tool string, args json.RawMessage) string

type gateKey struct{}

// WithToolGate attaches gate to ctx so that it is asked before tools run.
// code_execution runs tools itself instead of going through its caller's
// pipeline, so a caller that refuses some calls (the agent's refusal ledger)
// passes its check this way and has it asked inside the sandbox as well.
func WithToolGate(ctx context.Context, gate Gate) context.Context {
	return context.WithValue(ctx, gateKey{}, gate)
}

// ToolGate returns the gate attached to ctx, or nil.
func ToolGate(ctx context.Context) Gate {
	gate, _ := ctx.Value(gateKey{}).(Gate)
	return gate
}
