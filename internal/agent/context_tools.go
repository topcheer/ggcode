package agent

import (
	"context"
	"errors"
)

type toolCallIDKey struct{}

// ToolCallIDFromContext returns the id of the tool call that ctx is executing,
// or "" when ctx is not inside a tool call. An interactive approval handler
// uses it to name the call in the permission request it shows or sends: an ACP
// session/request_permission must carry the toolCallId of the call it is about.
func ToolCallIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(toolCallIDKey{}).(string)
	return id
}

func withToolCallID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, toolCallIDKey{}, id)
}

// ErrPolicyBlocked is the fatal turn error for a response the provider's
// safety policy blocked. A caller that reports why a turn ended can test for
// it with errors.Is (the ACP server answers with the schema's "refusal" stop
// reason); the message is what the user is shown.
var ErrPolicyBlocked = errors.New("agent: response blocked by provider safety filter (task did not complete)")
