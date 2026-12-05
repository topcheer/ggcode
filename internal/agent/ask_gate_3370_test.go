package agent

import (
	"encoding/json"

	"github.com/topcheer/ggcode/internal/provider"
)

var tc3370 = provider.ToolCallDelta{Name: "edit_file", Arguments: json.RawMessage(`{"file_path":"/tmp/c/z.go"}`)}
