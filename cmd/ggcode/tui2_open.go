package main

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/session"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
)

// runOpenTUI is the opt-in --tui=opentui frontend. It reuses the same agent,
// permission policy, and session store as the Bubble Tea REPL, wiring them
// through tui2.AgentBackend.
func runOpenTUI(
	ag *agent.Agent,
	policy permission.PermissionPolicy,
	cfg *config.Config,
	store session.Store,
	workingDir, resumeID string,
	startupNotices []string,
	registry *toolpkg.Registry,
) error {
	var ses *session.Session
	if store != nil && resumeID != "" && resumeID != "__new__" {
		if loaded, err := store.Load(resumeID); err != nil {
			debug.Log("tui2", "resume load %s: %v", resumeID, err)
		} else if loaded != nil {
			ses = loaded
		}
	}
	if ses == nil {
		ses = newOpenTUISession(cfg, workingDir)
		if store != nil {
			if err := store.Save(ses); err != nil {
				debug.Log("tui2", "save new session: %v", err)
			}
		}
	}

	backend := tui2.NewAgentBackend(ag, policy)
	activateTUISession(ag, backend, store, ses)
	applySessionProvider(ag, cfg, ses)

	msgs := make([]tui2.Message, 0, 1+len(ses.Messages))
	var notices []string
	for _, notice := range startupNotices {
		if strings.TrimSpace(notice) != "" {
			notices = append(notices, notice)
		}
	}
	if len(notices) > 0 {
		msgs = append(msgs, tui2.Message{Role: "system", Text: strings.Join(notices, "\n\n")})
	}
	msgs = append(msgs, messagesFromSession(ses)...)

	var sh *tui2.Shell
	sh = tui2.New(tui2.Options{
		Title:           "ggcode \u00b7 opentui",
		SessionName:     ses.Title,
		Model:           cfg.Model,
		Vendor:          cfg.Vendor,
		Backend:         backend,
		Messages:        msgs,
		Sessions:        loadSessionSummaries(store, workingDir, ses.ID, ses.Title),
		ActiveSessionID: ses.ID,
		ModelOptions:    openTUIModelOptions(cfg),
		OnSessionSelect: func(id string) {
			loaded, err := store.Load(id)
			if err != nil || loaded == nil {
				sh.SetStatus("Failed to load session")
				debug.Log("tui2", "switch session %s: %v", id, err)
				return
			}
			activateTUISession(ag, backend, store, loaded)
			applySessionProvider(ag, cfg, loaded)
			sh.SetMessages(messagesFromSession(loaded))
			sh.SetSessions(loadSessionSummaries(store, workingDir, loaded.ID, loaded.Title), loaded.ID)
			sh.SetStatus("Switched to " + loaded.Title)
		},
		OnNewSession: func() {
			ns := newOpenTUISession(cfg, workingDir)
			if store != nil {
				if err := store.Save(ns); err != nil {
					debug.Log("tui2", "save new session: %v", err)
				}
			}
			activateTUISession(ag, backend, store, ns)
			sh.SetMessages(nil)
			sh.SetSessions(loadSessionSummaries(store, workingDir, ns.ID, ns.Title), ns.ID)
			sh.SetStatus("Started new session")
		},
		OnSessionRename: func(id, title string) error {
			if store == nil {
				return fmt.Errorf("session store unavailable")
			}
			target, err := store.Load(id)
			if err != nil {
				return err
			}
			if target == nil {
				return fmt.Errorf("session not found")
			}
			target.Title = title
			target.UpdatedAt = time.Now()
			if err := store.AppendMetaToDisk(target); err != nil {
				return err
			}
			if cur := backend.Session(); cur != nil && cur.ID == id {
				cur.Title = title
				cur.UpdatedAt = target.UpdatedAt
			}
			return nil
		},
		OnSessionPin: func(id string, pinned bool) error {
			if store == nil {
				return fmt.Errorf("session store unavailable")
			}
			target, err := store.Load(id)
			if err != nil {
				return err
			}
			if target == nil {
				return fmt.Errorf("session not found")
			}
			if err := store.SetPinned(target, pinned); err != nil {
				return err
			}
			activeID, activeTitle := "", ""
			if cur := backend.Session(); cur != nil {
				activeID, activeTitle = cur.ID, cur.Title
			}
			sh.SetSessions(loadSessionSummaries(store, workingDir, activeID, activeTitle), activeID)
			return nil
		},
		OnModelSwitch: func(vendor, endpoint, model string) error {
			if cfg == nil {
				return fmt.Errorf("config unavailable")
			}
			if err := cfg.SetActiveSelection(vendor, endpoint, model); err != nil {
				return err
			}
			resolved, prov, err := agentruntime.ResolveCurrentSelection(cfg)
			if err != nil {
				return err
			}
			if ag != nil {
				agentruntime.ApplyProviderToAgent(ag, prov, resolved)
			}
			if err := cfg.Save(); err != nil {
				debug.Log("tui2", "save config after model switch: %v", err)
			}
			if cur := backend.Session(); cur != nil {
				cur.Vendor = vendor
				cur.Endpoint = endpoint
				cur.Model = model
				cur.UpdatedAt = time.Now()
				if store != nil {
					if err := store.AppendMetaToDisk(cur); err != nil {
						debug.Log("tui2", "persist model switch: %v", err)
					}
				}
				sh.SetSessions(loadSessionSummaries(store, workingDir, cur.ID, cur.Title), cur.ID)
			}
			return nil
		},
		OnSessionDelete: func(id string) error {
			if store == nil {
				return fmt.Errorf("session store unavailable")
			}
			cur := backend.Session()
			deletingActive := cur != nil && cur.ID == id
			if err := store.Delete(id); err != nil {
				return err
			}
			if deletingActive {
				ns := newOpenTUISession(cfg, workingDir)
				if err := store.Save(ns); err != nil {
					debug.Log("tui2", "save replacement session: %v", err)
				}
				activateTUISession(ag, backend, store, ns)
				sh.SetMessages(nil)
				sh.SetSessions(loadSessionSummaries(store, workingDir, ns.ID, ns.Title), ns.ID)
				sh.SetStatus("Deleted session \u00b7 started new session")
				return nil
			}
			if cur != nil {
				sh.SetSessions(loadSessionSummaries(store, workingDir, cur.ID, cur.Title), cur.ID)
			} else {
				sh.SetSessions(loadSessionSummaries(store, workingDir, "", ""), "")
			}
			sh.SetStatus("Deleted session")
			return nil
		},
		OnTurnComplete: func() {
			cur := backend.Session()
			if cur == nil {
				return
			}
			sh.SetSessions(loadSessionSummaries(store, workingDir, cur.ID, cur.Title), cur.ID)
		},
	})
	wireOpenTUIAskUser(registry, sh)
	err := sh.Run()
	if !sh.Running() {
		backend.SyncSession()
	}
	return err
}

// openTUIModelOptions enumerates every configured vendor/endpoint model for
// the tui2 model picker, preserving config order while deduplicating.
func openTUIModelOptions(cfg *config.Config) []tui2.ModelOption {
	if cfg == nil {
		return nil
	}
	vendors := make([]string, 0, len(cfg.Vendors))
	for vendor := range cfg.Vendors {
		vendors = append(vendors, vendor)
	}
	sort.Strings(vendors)
	out := make([]tui2.ModelOption, 0)
	for _, vendor := range vendors {
		vc := cfg.Vendors[vendor]
		endpoints := make([]string, 0, len(vc.Endpoints))
		for endpoint := range vc.Endpoints {
			endpoints = append(endpoints, endpoint)
		}
		sort.Strings(endpoints)
		for _, endpoint := range endpoints {
			ep := vc.Endpoints[endpoint]
			models := make([]string, 0, len(ep.Models)+3)
			add := func(m string) {
				m = strings.TrimSpace(m)
				if m == "" {
					return
				}
				for _, existing := range models {
					if existing == m {
						return
					}
				}
				models = append(models, m)
			}
			for _, m := range ep.Models {
				add(m)
			}
			add(ep.SelectedModel)
			add(ep.DefaultModel)
			if cfg.Vendor == vendor && cfg.Endpoint == endpoint {
				add(cfg.Model)
			}
			vendorName := strings.TrimSpace(vc.DisplayName)
			if vendorName == "" {
				vendorName = vendor
			}
			for _, model := range models {
				out = append(out, tui2.ModelOption{
					Vendor:       vendor,
					Endpoint:     endpoint,
					Model:        model,
					VendorName:   vendorName,
					EndpointName: endpoint,
				})
			}
		}
	}
	return out
}

// newOpenTUISession builds a fresh session seeded with the workspace/model and
// configured default permission mode.
func newOpenTUISession(cfg *config.Config, workingDir string) *session.Session {
	ns := session.NewSession(cfg.Vendor, cfg.Endpoint, cfg.Model)
	ns.Workspace = workingDir
	if cfg.DefaultMode != "" {
		ns.PermissionMode = cfg.DefaultMode
	}
	return ns
}

// wireOpenTUIAskUser routes the ask_user tool (and MCP elicitation, which
// shares the same handler) to the opentui questionnaire modal.
func wireOpenTUIAskUser(registry *toolpkg.Registry, sh *tui2.Shell) {
	if registry == nil || sh == nil {
		return
	}
	tl, ok := registry.Get("ask_user")
	if !ok {
		return
	}
	ask, ok := tl.(*toolpkg.AskUserTool)
	if !ok {
		return
	}
	ask.SetHandler(sh.RequestAskUser)
}

// applySessionProvider switches the live agent provider when a resumed or
// selected session was created with a different vendor/endpoint/model than
// the global config selection. The config itself is left untouched so other
// sessions keep their own selection.
func applySessionProvider(ag *agent.Agent, cfg *config.Config, ses *session.Session) {
	if ag == nil || cfg == nil || ses == nil {
		return
	}
	vendor := strings.TrimSpace(ses.Vendor)
	endpoint := strings.TrimSpace(ses.Endpoint)
	model := strings.TrimSpace(ses.Model)
	if vendor == "" && endpoint == "" && model == "" {
		return
	}
	if vendor == "" {
		vendor = cfg.Vendor
	}
	if endpoint == "" {
		endpoint = cfg.Endpoint
	}
	if model == "" {
		model = cfg.Model
	}
	if vendor == cfg.Vendor && endpoint == cfg.Endpoint && model == cfg.Model {
		return
	}
	resolved, prov, err := agentruntime.ResolveSelection(cfg, vendor, endpoint, model)
	if err != nil {
		debug.Log("tui2", "session provider %s/%s/%s: %v", vendor, endpoint, model, err)
		return
	}
	agentruntime.ApplyProviderToAgent(ag, prov, resolved)
}

// activateTUISession swaps the agent context and backend store reference to ses.
func activateTUISession(ag *agent.Agent, backend *tui2.AgentBackend, store session.Store, ses *session.Session) {
	if ag == nil || ses == nil {
		return
	}
	ag.Clear()
	ag.SetSessionID(ses.ID)
	var instrSink agent.KeyedInstructionSink
	if store != nil {
		if is, ok := store.(session.InstructionStore); ok {
			instrSink = is
		}
	}
	ag.AttachKeyedInstructions(ses.ID, ses.KeyedInstructions, instrSink)
	agentruntime.RestoreSessionIntoAgent(ag, ses)
	backend.AttachSession(store, ses)
}

func messagesFromSession(ses *session.Session) []tui2.Message {
	if ses == nil {
		return nil
	}
	src := ses.Messages
	if len(src) == 0 {
		src = ses.ContextMessages
	}
	out := make([]tui2.Message, 0, len(src))
	for _, m := range src {
		var parts []string
		for _, b := range m.Content {
			if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
				parts = append(parts, b.Text)
			}
		}
		text := strings.Join(parts, "\n\n")
		if strings.TrimSpace(text) == "" {
			continue
		}
		switch m.Role {
		case "user":
			out = append(out, tui2.Message{Role: "user", Text: text})
		case "assistant":
			out = append(out, tui2.Message{Role: "assistant", Text: text})
		}
	}
	return out
}

func loadSessionSummaries(store session.Store, workingDir, activeID, activeTitle string) []tui2.SessionSummary {
	if store == nil {
		return nil
	}
	list, err := store.ListForWorkspace(workingDir)
	if err != nil {
		debug.Log("tui2", "list sessions: %v", err)
	}
	sort.SliceStable(list, func(i, j int) bool {
		return list[i].UpdatedAt.After(list[j].UpdatedAt)
	})
	// Pinned sessions come first (after the active entry), preserving recency
	// order within each group.
	ordered := make([]*session.Session, 0, len(list))
	for _, s := range list {
		if s != nil && s.Pinned {
			ordered = append(ordered, s)
		}
	}
	for _, s := range list {
		if s != nil && !s.Pinned {
			ordered = append(ordered, s)
		}
	}
	list = ordered
	const maxSidebarSessions = 50
	out := make([]tui2.SessionSummary, 0, maxSidebarSessions)
	seenActive := false
	if activeID != "" && activeTitle != "" {
		out = append(out, tui2.SessionSummary{ID: activeID, Title: activeTitle, Detail: "current"})
		seenActive = true
	}
	for _, s := range list {
		if s == nil || s.ID == "" {
			continue
		}
		if s.ID == activeID {
			detail := s.Model
			if strings.TrimSpace(detail) == "" {
				detail = "opentui"
			}
			detail += " \u00b7 " + shortSessionLabel(s.UpdatedAt)
			if len(out) > 0 && out[0].ID == activeID {
				out[0].Detail = detail
				out[0].Pinned = s.Pinned
			} else {
				title := s.Title
				if strings.TrimSpace(title) == "" {
					title = "New session"
				}
				out = append([]tui2.SessionSummary{{ID: activeID, Title: title, Detail: detail, Pinned: s.Pinned}}, out...)
				if len(out) > maxSidebarSessions {
					out = out[:maxSidebarSessions]
				}
				seenActive = true
			}
			continue
		}
		if len(out) >= maxSidebarSessions {
			break
		}
		title := s.Title
		if strings.TrimSpace(title) == "" {
			title = "New session"
		}
		detail := s.Model
		if strings.TrimSpace(detail) == "" {
			detail = "opentui"
		}
		out = append(out, tui2.SessionSummary{
			ID:     s.ID,
			Title:  title,
			Detail: detail + " \u00b7 " + shortSessionLabel(s.UpdatedAt),
			Pinned: s.Pinned,
		})
	}
	if !seenActive && activeID != "" {
		title := activeTitle
		if strings.TrimSpace(title) == "" {
			title = "New session"
		}
		out = append([]tui2.SessionSummary{{ID: activeID, Title: title, Detail: "current"}}, out...)
		if len(out) > maxSidebarSessions {
			out = out[:maxSidebarSessions]
		}
	}
	return out
}

func shortSessionLabel(t time.Time) string {
	if t.IsZero() {
		return "new"
	}
	return t.Local().Format("01-02 15:04")
}
