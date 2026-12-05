package toolreplay

import (
	"errors"

	"github.com/topcheer/ggcode/internal/tool"
)

type Recorder struct {
	inner tool.Tool
	tape  *Tape
}

type Replayer struct {
	inner      tool.Tool
	tape       *Tape
	strictFIFO bool
	fallback   bool
}

var ErrNoReplayEntry = errors.New("toolreplay: no recorded entry for this tool call and fallback is disabled")
