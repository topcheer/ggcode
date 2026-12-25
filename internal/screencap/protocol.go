// Package screencap runs ScreenCaptureKit in a recyclable helper process
// instead of a long-lived seat.
//
// The first in-process capture creates ScreenCaptureKit's ReplayKit daemon
// proxy, which lives for the rest of the process and, after every replayd
// restart, re-connects in a tight loop when the sandboxed daemon cannot read
// the executable's path (an external disk) - leaking ~150 native allocations
// per attempt (13 GB in three days; #6316). A seat therefore keeps
// ScreenCaptureKit out of its own process: when its executable sits outside
// the boot disk it spawns a copy of itself - the same binary, placed on the
// boot disk - as `ggcode screen-capture-helper`, and asks it for frames over
// stdin/stdout. The helper recycles itself (idle, age and memory budgets in
// Serve), so the leak can never accumulate in a seat.
//
// The protocol is newline-JSON: one request header per line, then one
// response header per line followed by Len raw bytes (RGBA8, top-down,
// Stride bytes per row) when Len > 0. Only stdin/stdout are used; nothing
// listens on a socket.
package screencap

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Operations of the protocol.
const (
	OpPing       = "ping"        // perms + version, no payload
	OpGrab       = "grab"        // one display frame
	OpGrabWindow = "grab_window" // one window of a process, without raising it
)

// MaxPayload caps a frame the helper may hand back (a 4K display downscaled
// to the long edge ggcode asks for is a few MB; the cap only stops a corrupt
// header from making the reader allocate without bound).
const MaxPayload = 512 << 20

// Request is one header line from the seat to the helper.
type Request struct {
	Op         string `json:"op"`
	DisplayID  uint32 `json:"displayID,omitempty"`
	MaxEdge    int    `json:"maxEdge,omitempty"`
	ShowCursor bool   `json:"showCursor,omitempty"`
	Backend    string `json:"backend,omitempty"`
	TimeoutMs  int    `json:"timeoutMs,omitempty"`
	PID        int    `json:"pid,omitempty"`
	Title      string `json:"title,omitempty"`
	Frame      [4]int `json:"frame"` // x, y, w, h in points (arrays never omit)
}

// Response is one header line from the helper to the seat; Len bytes of
// payload follow when Len > 0.
type Response struct {
	OK      bool   `json:"ok"`
	Err     string `json:"err,omitempty"`
	W       int    `json:"w,omitempty"`
	H       int    `json:"h,omitempty"`
	Stride  int    `json:"stride,omitempty"`
	Len     int    `json:"len,omitempty"`
	Used    [4]int `json:"used,omitempty"` // grab_window: the frame the capture used
	Version string `json:"version,omitempty"`
	Perms   *Perms `json:"perms,omitempty"`
}

// Perms reports the helper process's macOS permissions (ping).
type Perms struct {
	ScreenCapture bool `json:"screenCapture"`
	Accessibility bool `json:"accessibility"`
}

// ErrUnsupported is answered by a helper built without in-process capture
// (non-darwin, or darwin without cgo).
var ErrUnsupported = errors.New("screencap: in-process capture is unsupported in this build")

// ErrPayload is returned for an oversized or truncated payload.
var ErrPayload = errors.New("screencap: payload does not match its header")

// writeRequest writes one request header line.
func writeRequest(w io.Writer, req *Request) error {
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s\n", b)
	return err
}

// writeMessage writes one response header line plus its payload.
func writeMessage(w io.Writer, resp *Response, payload []byte) error {
	resp.Len = len(payload)
	b, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	if _, err := w.Write(append(b, '\n')); err != nil {
		return err
	}
	if resp.Len > 0 {
		if _, err := w.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

// readRequest reads one request header line; io.EOF ends the session.
func readRequest(br *bufio.Reader) (*Request, error) {
	line, err := br.ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		return nil, fmt.Errorf("screencap: bad request: %w", err)
	}
	return &req, nil
}

// readMessage reads one response header line plus its payload.
func readMessage(br *bufio.Reader) (*Response, []byte, error) {
	line, err := br.ReadBytes('\n')
	if err != nil {
		return nil, nil, err
	}
	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return nil, nil, fmt.Errorf("screencap: bad response: %w", err)
	}
	if resp.Len < 0 || resp.Len > MaxPayload {
		return &resp, nil, fmt.Errorf("%w: len %d", ErrPayload, resp.Len)
	}
	payload := make([]byte, resp.Len)
	if _, err := io.ReadFull(br, payload); err != nil {
		return &resp, nil, fmt.Errorf("%w: %v", ErrPayload, err)
	}
	return &resp, payload, nil
}
