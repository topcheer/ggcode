package main

// peer_observe.go: the per-seat reading behind /api/observe/seats and the
// snapshot. Go cannot attribute heap bytes to a goroutine, so a seat is
// sized by what it owns: its transcript panel, its Room ring, its background
// jobs, its image cache, its context window, and the goroutines its turns
// spawn (labelled seat=<name> in the goroutine profile). The heap itself is
// process-wide and attributed by allocation site (/api/observe/heap).
//
// Everything here is read at call time from locks and atomics; nothing is
// cached, and nothing blocks the UI: the transcript size is asked on the UI
// goroutine with a timeout and reports 0 if the UI cannot answer.

import (
	"sort"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/memreclaim"
	"github.com/topcheer/ggcode/internal/observe"
	"github.com/topcheer/ggcode/internal/peers"
)

// observeSeats sizes every agent hosted in the process: the home agent
// first, then each seat in name order.
func (h *peerHost) observeSeats() []observe.Seat {
	if h == nil {
		return []observe.Seat{}
	}
	out := make([]observe.Seat, 0, 8)
	if home := h.homeSeatMetrics(); home.Name != "" {
		out = append(out, home)
	}
	type named struct {
		name string
		seat *peerSeat
	}
	h.seatsMu.Lock()
	seats := make([]named, 0, len(h.seats))
	for n, s := range h.seats {
		seats = append(seats, named{name: n, seat: s})
	}
	h.seatsMu.Unlock()
	sort.Slice(seats, func(i, j int) bool { return seats[i].name < seats[j].name })
	for _, ns := range seats {
		out = append(out, h.seatMetrics(ns.name, ns.seat))
	}
	return out
}

// seatMetrics is one member's reading.
func (h *peerHost) seatMetrics(name string, s *peerSeat) observe.Seat {
	out := observe.Seat{Name: name}
	if s == nil {
		out.Status = "gone"
		return out
	}
	out.Role, out.Workspace, out.Model = s.spec.Role, s.spec.Workspace, s.spec.Model
	if s.cfg != nil && out.Model == "" {
		out.Model = s.cfg.Model
	}
	applyFleetRecord(&out, h.fleetAgent(name))
	if s.shell != nil {
		info := s.shell.BackendInfo()
		if info.Model != "" {
			out.Model = info.Model
		}
		out.SessionID = info.SessionID
		out.Context = observe.SeatContext{
			UsedTokens:        info.ContextUsed,
			WindowTokens:      info.ContextWindow,
			InputTokens:       info.InputTokens,
			OutputTokens:      info.OutputTokens,
			CacheReadTokens:   info.CacheReadTokens,
			CacheWriteTokens:  info.CacheWriteTokens,
			PromptTokensTotal: info.PromptTokensTotal,
		}
		items, bytes := s.shell.TranscriptStatsSync()
		out.Transcript = observe.SeatSize{Items: items, Bytes: bytes}
		entries, decoded, encoded := s.shell.ImageCacheStats()
		out.ImageCache = observe.SeatImageCache{Entries: entries, DecodedBytes: decoded, EncodedBytes: encoded}
	}
	if s.ag != nil {
		if reg := s.ag.ToolRegistry(); reg != nil {
			out.Tools = len(reg.List())
			if jm := reg.JobManager(); jm != nil {
				m := jm.Metrics()
				out.Jobs.Running = m.Running
				out.Jobs.BufferedLines = m.BufferedLines
				out.Jobs.BufferedBytes = m.BufferedBytes
			}
		}
		if out.SessionID == "" {
			out.SessionID = s.ag.SessionID()
		}
	}
	return out
}

// homeSeatMetrics sizes the home agent from its shell and its fleet record.
func (h *peerHost) homeSeatMetrics() observe.Seat {
	out := observe.Seat{Name: homeAgentName}
	home := h.fleetAgent(homeAgentName)
	applyFleetRecord(&out, home)
	if h.fleet != nil {
		out.Workspace = h.fleet.HostWorkspace()
	}
	if h.homeShell == nil {
		return out
	}
	sh := h.homeShell()
	if sh == nil {
		out.Status = "no shell"
		return out
	}
	info := sh.BackendInfo()
	if info.Model != "" {
		out.Model = info.Model
	}
	out.SessionID = info.SessionID
	out.Context = observe.SeatContext{
		UsedTokens:        info.ContextUsed,
		WindowTokens:      info.ContextWindow,
		InputTokens:       info.InputTokens,
		OutputTokens:      info.OutputTokens,
		CacheReadTokens:   info.CacheReadTokens,
		CacheWriteTokens:  info.CacheWriteTokens,
		PromptTokensTotal: info.PromptTokensTotal,
	}
	items, bytes := sh.TranscriptStatsSync()
	out.Transcript = observe.SeatSize{Items: items, Bytes: bytes}
	entries, decoded, encoded := sh.ImageCacheStats()
	out.ImageCache = observe.SeatImageCache{Entries: entries, DecodedBytes: decoded, EncodedBytes: encoded}
	return out
}

// fleetAgent returns the roster record, or nil without a fleet.
func (h *peerHost) fleetAgent(name string) *peers.Agent {
	if h == nil || h.fleet == nil {
		return nil
	}
	a, ok := h.fleet.Agent(name)
	if !ok {
		return nil
	}
	return a
}

func applyFleetRecord(out *observe.Seat, a *peers.Agent) {
	if a == nil {
		return
	}
	out.Role = a.Role
	if a.Workspace != "" {
		out.Workspace = a.Workspace
	}
	if a.Model != "" {
		out.Model = a.Model
	}
	if a.SessionID != "" {
		out.SessionID = a.SessionID
	}
	out.Busy = a.Busy()
	switch {
	case out.Busy:
		out.Status = "working"
	case a.Status != "":
		out.Status = a.Status
	default:
		out.Status = "idle"
	}
	if a.Ring != nil {
		out.Ring.Items = a.Ring.Len()
	}
}

// observeSeatsFn adapts the host to the WebUI's seat source.
func (h *peerHost) observeSeatsFn() func() []observe.Seat {
	return h.observeSeats
}

// daemonObserveSeats is the headless (daemon / full serve) seat: there is no
// panel and no fleet, so the agent's session, registry and context window
// are what there is to size.
func daemonObserveSeats(ag *agent.Agent, cfg *config.Config, workspace string, busy func() bool) func() []observe.Seat {
	return func() []observe.Seat {
		seat := observe.Seat{Name: homeAgentName, Role: "main", Workspace: workspace, Status: "idle"}
		if cfg != nil {
			seat.Model = cfg.Model
		}
		if busy != nil && busy() {
			seat.Busy = true
			seat.Status = "working"
		}
		if ag != nil {
			seat.SessionID = ag.SessionID()
			if reg := ag.ToolRegistry(); reg != nil {
				seat.Tools = len(reg.List())
				if jm := reg.JobManager(); jm != nil {
					m := jm.Metrics()
					seat.Jobs.Running = m.Running
					seat.Jobs.BufferedLines = m.BufferedLines
					seat.Jobs.BufferedBytes = m.BufferedBytes
				}
			}
			if cm := ag.ContextManager(); cm != nil {
				seat.Context.WindowTokens = cm.ContextWindow()
				seat.Context.UsedTokens = cm.TokenCount()
			}
		}
		return []observe.Seat{seat}
	}
}

// memLimitStr renders GOMEMLIMIT for the tables; the unlimited value is
// shown as none.
func memLimitStr(bytes int64) string {
	if bytes <= 0 || bytes >= 1<<62 {
		return "none"
	}
	return memreclaim.MiB(uint64(bytes))
}
