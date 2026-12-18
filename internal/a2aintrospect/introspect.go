package a2aintrospect

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/a2a"
)

// Sources aggregates the eight v3 faces from real runtime sources (#5597
// + #5635 P2 plan face). All content is VERBATIM (user ruling: same
// workspace = trust domain, no redaction layers). Faces left nil are
// omitted from the snapshot.
type Sources struct {
	Status   func() *a2a.RuntimeStatus
	Inflight func() *a2a.RuntimeInflight

	// Conversation serves verbatim turns for the window before the cursor
	// (oldest-first), plus whether more exist (next cursor = opaque token
	// the implementation understands).
	Conversation func(cursor string, limit int) (turns []a2a.RuntimeConversationTurn, next string, truncated bool)

	// Activity serves recent tool events + touched files with the same
	// cursor contract.
	Activity func(cursor string, limit int) (events []a2a.RuntimeActivityEvent, files []a2a.RuntimeFileTouch, next string, truncated bool)

	Children func() *a2a.RuntimeChildren
	Schedule func() *a2a.RuntimeSchedule
	Env      func() *a2a.RuntimeEnv
	Plan     func() *a2a.RuntimePlan

	DefaultConvLimit int // default 20
	DefaultActLimit  int // default 50

	// Now overrides the snapshot clock in tests.
	Now func() time.Time
}

// MaxSnapshotLimit bounds a caller-supplied page size (limit_conversation /
// limit_activity). The request comes off the wire, and an unbounded limit
// used to overflow cursor+limit inside the slice adapters and panic the
// snapshot handler before it could answer.
const MaxSnapshotLimit = 1000

// snapshotLimit bounds a page size: non-positive values fall back to def,
// anything above MaxSnapshotLimit is clamped.
func snapshotLimit(n, def int) int {
	switch {
	case n <= 0:
		return def
	case n > MaxSnapshotLimit:
		return MaxSnapshotLimit
	}
	return n
}

func (s *Sources) convLimit(req a2a.SnapshotRequest) int {
	if req.LimitConv > 0 {
		return snapshotLimit(req.LimitConv, 20)
	}
	if s.DefaultConvLimit > 0 {
		return snapshotLimit(s.DefaultConvLimit, 20)
	}
	return 20
}

func (s *Sources) actLimit(req a2a.SnapshotRequest) int {
	if req.LimitAct > 0 {
		return snapshotLimit(req.LimitAct, 50)
	}
	if s.DefaultActLimit > 0 {
		return snapshotLimit(s.DefaultActLimit, 50)
	}
	return 50
}

func (s *Sources) wants(faces []string, face string) bool {
	if len(faces) == 0 {
		return true
	}
	for _, f := range faces {
		if strings.EqualFold(f, face) {
			return true
		}
	}
	return false
}

// RuntimeSnapshotV3 aggregates the wired faces. brief depth keeps headers
// and counters; full serves verbatim content with cursors.
func (s *Sources) RuntimeSnapshotV3(req a2a.SnapshotRequest) (*a2a.RuntimeSnapshotV3, error) {
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	snap := &a2a.RuntimeSnapshotV3{Schema: "v3", TakenAt: now().UTC().Format(time.RFC3339), Depth: req.Depth}
	if snap.Depth == "" {
		snap.Depth = a2a.DepthFull
	}
	faces := req.Faces
	// #5635 category pull: expand the category into its faces subset and
	// intersect with any explicit faces list (explicit faces still narrow
	// within the category; an unknown category name is a caller error the
	// agent-tool layer already rejects).
	if req.Category != "" {
		cat, ok := a2a.ExpandCategoryFaces(req.Category)
		if !ok {
			return nil, fmt.Errorf("unknown category %q (want mounts|state|content)", req.Category)
		}
		if len(faces) == 0 {
			faces = cat
		} else {
			set := make(map[string]bool, len(cat))
			for _, f := range cat {
				set[strings.ToLower(f)] = true
			}
			keep := faces[:0]
			for _, f := range faces {
				if set[strings.ToLower(f)] {
					keep = append(keep, f)
				}
			}
			faces = keep
		}
	}

	if s.wants(faces, "status") && s.Status != nil {
		snap.Status = s.Status()
	}
	if s.wants(faces, "inflight") && s.Inflight != nil {
		snap.Inflight = s.Inflight()
	}
	if s.wants(faces, "conversation") && s.Conversation != nil {
		limit := s.convLimit(req)
		if snap.Depth == a2a.DepthBrief {
			limit = 5
		}
		turns, next, trunc := s.Conversation(req.CursorConv, limit)
		if snap.Depth == a2a.DepthBrief {
			for i := range turns {
				if len(turns[i].Text) > 120 {
					turns[i].Text = turns[i].Text[:120] + "..."
				}
			}
		}
		snap.Conversation = &a2a.RuntimeConversation{Turns: turns, NextCursor: next, Truncated: trunc}
	}
	if s.wants(faces, "activity") && s.Activity != nil {
		limit := s.actLimit(req)
		if snap.Depth == a2a.DepthBrief {
			limit = 10
		}
		events, files, next, trunc := s.Activity(req.CursorAct, limit)
		snap.Activity = &a2a.RuntimeActivity{Events: events, Files: files, NextCursor: next, Truncated: trunc, Stats: ActivityStatsFromEvents(events)}
	}
	if s.wants(faces, "children") && s.Children != nil {
		snap.Children = s.Children()
	}
	if s.wants(faces, "schedule") && s.Schedule != nil {
		snap.Schedule = s.Schedule()
	}
	if s.wants(faces, "env") && s.Env != nil {
		snap.Env = s.Env()
	}
	if s.wants(faces, "plan") && s.Plan != nil {
		snap.Plan = s.Plan()
		if snap.Depth == a2a.DepthBrief {
			// summary ruling: brief keeps counts + statuses, drops item
			// bodies and team board tasks (fetch full depth for details).
			snap.Plan.Todos = nil
			snap.Plan.GoalNodes = nil
			for i := range snap.Plan.Teams {
				snap.Plan.Teams[i].Tasks = nil
			}
		}
	}
	return snap, nil
}

// ConversationFromTurns adapts a simple slice (no pagination) to the cursor
// contract: the cursor is a plain index into the remaining tail. A cursor
// outside [0, len] (stale after the turn list shrank, or garbage) has no
// position to resume from, so it yields an empty, untruncated page rather
// than restarting from the top; the page size is clamped to
// MaxSnapshotLimit so start+limit cannot overflow.
func ConversationFromTurns(all []a2a.RuntimeConversationTurn) func(cursor string, limit int) ([]a2a.RuntimeConversationTurn, string, bool) {
	return func(cursor string, limit int) ([]a2a.RuntimeConversationTurn, string, bool) {
		start := 0
		if cursor != "" {
			n, err := strconv.Atoi(cursor)
			if err != nil || n < 0 || n > len(all) {
				return nil, "", false
			}
			start = n
		}
		limit = snapshotLimit(limit, 20)
		end := start + limit
		trunc := false
		if end >= len(all) {
			end = len(all)
		} else {
			trunc = true
		}
		window := all[start:end]
		next := ""
		if trunc {
			next = strconv.Itoa(end)
		}
		return window, next, trunc
	}
}

// TailJSONL returns the last n non-empty lines of a JSONL file (oldest
// first). Missing file yields nil.
func TailJSONL(path string, n int) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var ring = make([]string, 0, n)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if len(ring) == n {
			copy(ring, ring[1:])
			ring[n-1] = line
		} else {
			ring = append(ring, line)
		}
	}
	return ring
}
