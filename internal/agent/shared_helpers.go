package agent

import "encoding/json"

func extractCommandFromToolCall(args json.RawMessage) string {
	return extractCommandFromArgs(args)
}
