package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/commands"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/safego"
)

// ---- model selector ----

// modelChoice is one entry of the model selector. id is what the client sends
// back: "vendor/endpoint/model".
type modelChoice struct {
	id          string
	name        string
	description string
}

func modelID(vendor, endpoint, model string) string {
	return vendor + "/" + endpoint + "/" + model
}

// parseModelID reads a model id. The model name may itself contain a slash
// (OpenRouter-style ids), so only the first two separate the parts.
func parseModelID(id string) (vendor, endpoint, model string, ok bool) {
	parts := strings.SplitN(id, "/", 3)
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}

// modelChoices lists the models a session can be switched to: every model
// configured for an endpoint, the session's endpoint first. A model of the
// session's endpoint is named by the model alone; any other carries its
// endpoint in the name, so that two endpoints' same-named models stay apart.
func (h *Handler) modelChoices(session *Session) []modelChoice {
	if h.cfg == nil {
		return nil
	}
	currentVendor, currentEndpoint, currentModel := h.sessionModel(session)

	var own, other []modelChoice
	seen := map[string]bool{}
	add := func(list []modelChoice, vendor, endpoint, model string, isOwn bool) []modelChoice {
		id := modelID(vendor, endpoint, model)
		if seen[id] {
			return list
		}
		seen[id] = true
		choice := modelChoice{id: id, description: vendor + " / " + endpoint}
		if isOwn {
			choice.name = model
		} else {
			choice.name = fmt.Sprintf("%s (%s/%s)", model, vendor, endpoint)
		}
		return append(list, choice)
	}
	for _, vendor := range h.cfg.VendorNames() {
		vc := h.cfg.Vendors[vendor]
		for _, endpoint := range h.cfg.EndpointNames(vendor) {
			ep := vc.Endpoints[endpoint]
			isOwn := vendor == currentVendor && endpoint == currentEndpoint
			models := make([]string, 0, len(ep.Models)+2)
			for _, model := range ep.Models {
				if model != "" && !slices.Contains(models, model) {
					models = append(models, model)
				}
			}
			// The endpoint's selected and default models are choosable too,
			// whether or not its model list names them.
			for _, extra := range []string{ep.SelectedModel, ep.DefaultModel} {
				if extra != "" && !slices.Contains(models, extra) {
					models = append(models, extra)
				}
			}
			// An endpoint that cannot run - no credentials, say - offers
			// nothing: choosing one of its models could only fail.
			if len(models) == 0 || !h.modelCanRun(vendor, endpoint, models[0]) {
				continue
			}
			for _, model := range models {
				if isOwn {
					own = add(own, vendor, endpoint, model, true)
				} else {
					other = add(other, vendor, endpoint, model, false)
				}
			}
		}
	}
	// The model a session runs on is always among its choices, also when no
	// endpoint's list names it (--model, or a list edited since).
	if currentModel != "" && !seen[modelID(currentVendor, currentEndpoint, currentModel)] {
		own = append([]modelChoice{{
			id:          modelID(currentVendor, currentEndpoint, currentModel),
			name:        currentModel,
			description: currentVendor + " / " + currentEndpoint,
		}}, own...)
	}
	return append(own, other...)
}

// modelCanRun reports whether the configuration can build a provider for the
// model on the endpoint. Nothing is sent anywhere: the provider is only
// constructed, as it would be for a turn.
func (h *Handler) modelCanRun(vendor, endpoint, model string) bool {
	_, _, err := agentruntime.ResolveSelection(h.cfg, vendor, endpoint, model)
	return err == nil
}

// modelOption is the model selector, when the configuration has models to
// choose from.
func (h *Handler) modelOption(session *Session) (SessionConfigOption, bool) {
	choices := h.modelChoices(session)
	_, _, current := h.sessionModel(session)
	if len(choices) == 0 || current == "" {
		return SessionConfigOption{}, false
	}
	options := make(SessionConfigSelectOptions, 0, len(choices))
	for _, choice := range choices {
		options = append(options, SessionConfigSelectOption{
			Value:       choice.id,
			Name:        choice.name,
			Description: choice.description,
		})
	}
	vendor, endpoint, _ := h.sessionModel(session)
	return SessionConfigOption{
		Type:         "select",
		ID:           sessionConfigModel,
		Name:         "Model",
		Description:  "The model the session runs on",
		Category:     ConfigCategoryModel,
		CurrentValue: modelID(vendor, endpoint, current),
		Options:      options,
	}, true
}

// applySessionModel switches the session to the model value names: a listed
// id, or a model name that exactly one endpoint has. A model that cannot run
// leaves the session as it was.
func (h *Handler) applySessionModel(session *Session, loop *AgentLoop, value string) error {
	sel, err := h.resolveModelValue(session, value)
	if err != nil {
		return err
	}
	resolved, prov, err := agentruntime.ResolveSelection(h.cfg, sel.Vendor, sel.Endpoint, sel.Model)
	if err != nil {
		return fmt.Errorf("model %q cannot run: %w", value, err)
	}
	session.SetSelection(sel)
	if rt := session.Runtime(); rt != nil {
		rt.SetProvider(prov, resolved)
	}
	if loop != nil {
		loop.ApplyProvider(prov, resolved)
	}
	debug.Log("acp", "session %s model changed to %s/%s/%s", session.ID, sel.Vendor, sel.Endpoint, sel.Model)
	return nil
}

// resolveModelValue reads the value the client sent for the model option: an
// id of the selector ("vendor/endpoint/model"), or a model's name alone.
func (h *Handler) resolveModelValue(session *Session, value string) (ModelSelection, error) {
	value = strings.TrimSpace(value)
	if h.cfg == nil {
		return ModelSelection{}, errors.New("no configuration to resolve a model from")
	}
	if vendor, endpoint, model, ok := parseModelID(value); ok && h.endpointExists(vendor, endpoint) {
		// The value names a configured endpoint: the model runs there, or the
		// request fails rather than meaning some other endpoint's model.
		if _, _, err := agentruntime.ResolveSelection(h.cfg, vendor, endpoint, model); err != nil {
			return ModelSelection{}, fmt.Errorf("model %q cannot run: %w", model, err)
		}
		return ModelSelection{Vendor: vendor, Endpoint: endpoint, Model: model}, nil
	}

	// A bare model name: unambiguous only if exactly one endpoint has it.
	var matches []ModelSelection
	for _, vendor := range h.cfg.VendorNames() {
		for _, endpoint := range h.cfg.EndpointNames(vendor) {
			ep := h.cfg.Vendors[vendor].Endpoints[endpoint]
			if slices.Contains(ep.Models, value) || value == ep.SelectedModel || value == ep.DefaultModel {
				matches = append(matches, ModelSelection{Vendor: vendor, Endpoint: endpoint, Model: value})
			}
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		var ids []string
		for _, m := range matches {
			ids = append(ids, modelID(m.Vendor, m.Endpoint, m.Model))
		}
		return ModelSelection{}, fmt.Errorf("model %q is offered by several endpoints; name one: %s", value, strings.Join(ids, ", "))
	}
	// The list can run long with many endpoints: name the first and count the rest.
	ids := h.modelIDs(session)
	if len(ids) > 12 {
		ids = append(ids[:12:12], fmt.Sprintf("… (%d more)", len(h.modelIDs(session))-12))
	}
	return ModelSelection{}, fmt.Errorf("unknown model %q; available models: %s", value, strings.Join(ids, ", "))
}

func (h *Handler) endpointExists(vendor, endpoint string) bool {
	vc, ok := h.cfg.Vendors[vendor]
	if !ok {
		return false
	}
	_, ok = vc.Endpoints[endpoint]
	return ok
}

// modelIDs is the model selector's value list, for an error message.
func (h *Handler) modelIDs(session *Session) []string {
	choices := h.modelChoices(session)
	ids := make([]string, 0, len(choices))
	for _, choice := range choices {
		ids = append(ids, choice.id)
	}
	return ids
}

// ---- thought level ----

// thoughtLevelAuto is the thought level that leaves the reasoning depth to
// the model.
const thoughtLevelAuto = "auto"

// thoughtLevels are the thought levels a model can be set to, lowest first.
var thoughtLevels = []string{thoughtLevelAuto, "low", "medium", "high"}

// sessionProvider is the provider the session's next model call goes to.
func (h *Handler) sessionProvider(session *Session) provider.Provider {
	if rt := session.Runtime(); rt != nil {
		if prov, _ := rt.Provider(); prov != nil {
			return prov
		}
	}
	return h.prov
}

// thoughtLevelOption is the thought-level selector, offered where the model
// can be told how hard to reason.
func (h *Handler) thoughtLevelOption(session *Session) (SessionConfigOption, bool) {
	if _, ok := h.sessionProvider(session).(provider.ReasoningEffortProvider); !ok {
		return SessionConfigOption{}, false
	}
	current := thoughtLevelAuto
	if effort := session.ReasoningEffort(); effort != nil {
		current = effortLabel(*effort)
	} else if _, resolved := h.runtimeProvider(session); resolved != nil {
		current = effortLabel(resolved.ReasoningEffort)
	}
	options := make(SessionConfigSelectOptions, 0, len(thoughtLevels))
	for _, level := range thoughtLevels {
		name := level
		if level == thoughtLevelAuto {
			name = "Auto"
		}
		options = append(options, SessionConfigSelectOption{Value: level, Name: name})
	}
	return SessionConfigOption{
		Type:         "select",
		ID:           sessionConfigThoughtLevel,
		Name:         "Thought level",
		Description:  "How hard the model reasons before it answers",
		Category:     ConfigCategoryThoughtLevel,
		CurrentValue: current,
		Options:      options,
	}, true
}

// effortLabel is the option value for a reasoning effort: "auto" for none.
func effortLabel(effort string) string {
	effort = strings.ToLower(strings.TrimSpace(effort))
	if !slices.Contains([]string{"low", "medium", "high"}, effort) {
		return thoughtLevelAuto
	}
	return effort
}

// applyThoughtLevel sets the thought level the client chose. It is the
// session's from here on: the next turn's model calls start with it, and the
// turn in flight from its next call.
func (h *Handler) applyThoughtLevel(session *Session, loop *AgentLoop, value string) error {
	value = strings.TrimSpace(value)
	if !slices.Contains(thoughtLevels, value) {
		return fmt.Errorf("unknown thought level %q; available levels: %s", value, strings.Join(thoughtLevels, ", "))
	}
	effort := value
	if value == thoughtLevelAuto {
		effort = ""
	}
	session.SetReasoningEffort(effort)
	if loop != nil {
		loop.ApplyReasoningEffort(effort)
	}
	debug.Log("acp", "session %s thought level changed to %s", session.ID, value)
	return nil
}

func (h *Handler) runtimeProvider(session *Session) (provider.Provider, *config.ResolvedEndpoint) {
	if rt := session.Runtime(); rt != nil {
		return rt.Provider()
	}
	return nil, nil
}

// ---- client-set titles ----

// handleSessionSetTitle is session/set_title: the client names a session. The
// session need not be active: one the client found through session/list is
// renamed where it is stored.
func (h *Handler) handleSessionSetTitle(params json.RawMessage) (interface{}, error) {
	if !h.initialized {
		return nil, notInitialized()
	}
	var req SetSessionTitleRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, invalidParams("parsing session/set_title params: %v", err)
	}
	title := normalizeTitle(req.Title)
	if title == "" {
		return nil, invalidParams("session/set_title requires a title with text in it")
	}

	h.sessionsMu.RLock()
	session, active := h.sessions[req.SessionID]
	h.sessionsMu.RUnlock()
	if !active {
		stored, err := h.renameStoredSession(req.SessionID, title)
		if err != nil {
			return nil, err
		}
		return SetSessionTitleResponse{Title: stored}, nil
	}

	session.SetTitleByClient(title)
	h.persistSession(session)
	// Every client showing the session gets to see the new name; the one that
	// asked also has it in this response.
	h.notifySessionInfo(session.ID, title)
	return SetSessionTitleResponse{Title: title}, nil
}

// renameStoredSession titles a session that is not active, in its file.
func (h *Handler) renameStoredSession(sessionID, title string) (string, error) {
	if !validSessionID(sessionID) {
		return "", unknownSession(sessionID)
	}
	session, err := LoadSession(h.sessionsDir, sessionID)
	if err != nil {
		if session, err = h.loadSessionFromWorkspaces(sessionID); err != nil {
			return "", unknownSession(sessionID)
		}
	}
	session.SetTitleByClient(title)
	if dir := session.SaveDir(); dir != "" {
		if err := session.Save(dir); err != nil {
			return "", fmt.Errorf("storing the title of session %s: %w", sessionID, err)
		}
	}
	debug.Log("acp", "stored session %s renamed", sessionID)
	return title, nil
}

// ---- telling the client about a session ----

// announceSession tells the client what a session it just heard of offers:
// the slash commands it may be sent, and the context the session starts with.
// It runs once the client has the response that names the session.
func (h *Handler) announceSession(session *Session) {
	h.notifyAvailableCommands(session)
	h.notifyUsage(session)
}

// notifySessionInfo tells the client the session's title changed.
func (h *Handler) notifySessionInfo(sessionID, title string) {
	if err := h.transport.WriteNotificationReliable("session/update", SessionUpdateParams{
		SessionID: sessionID,
		Update: SessionUpdate{
			Type:      UpdateSessionInfo,
			Title:     title,
			UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		},
	}); err != nil {
		debug.Log("acp", "session_info_update for session %s failed: %v", sessionID, err)
	}
}

// notifyConfigOptions sends the complete configuration state, as the ACP
// spec asks whenever the agent changed an option itself.
func (h *Handler) notifyConfigOptions(session *Session) {
	if err := h.transport.WriteNotificationReliable("session/update", SessionUpdateParams{
		SessionID: session.ID,
		Update:    SessionUpdate{Type: UpdateConfigOption, ConfigOptions: h.configOptionsFor(session)},
	}); err != nil {
		debug.Log("acp", "config_option_update for session %s failed: %v", session.ID, err)
	}
}

// usageUpdate is the usage_update for a context of used tokens in a window of
// size, with the session's cost so far. Nil while the window is unknown: the
// update requires a size, and a guess would mislead the client's context gauge.
func usageUpdate(used, size int, snap UsageSnapshot) *SessionUpdate {
	if size <= 0 {
		return nil
	}
	if used < 0 {
		used = 0
	}
	update := &SessionUpdate{
		Type: UpdateUsage,
		Used: uint64Ptr(uint64(used)),
		Size: uint64Ptr(uint64(size)),
	}
	if snap.Cost != nil {
		update.Cost = &Cost{Amount: *snap.Cost, Currency: "USD"}
	}
	return update
}

// notifyUsage reports the context a session has when no turn supplies it:
// after the session was set up, from what the last turn left or the window
// the session's model has.
func (h *Handler) notifyUsage(session *Session) {
	snap := session.UsageSnapshot()
	used, size := snap.ContextUsed, snap.ContextSize
	if size <= 0 {
		if _, resolved := h.runtimeProvider(session); resolved != nil {
			size = resolved.ContextWindow
		}
	}
	update := usageUpdate(used, size, snap)
	if update == nil {
		return
	}
	if err := h.transport.WriteNotificationReliable("session/update", SessionUpdateParams{
		SessionID: session.ID,
		Update:    *update,
	}); err != nil {
		debug.Log("acp", "usage_update for session %s failed: %v", session.ID, err)
	}
}

// persistSession stores the state of a session that a change outside a turn
// touched - its mode, model, thought level or title - so that it survives a
// restart. A session without a turn has no file yet; its first turn writes one.
func (h *Handler) persistSession(session *Session) {
	h.sessionsMu.RLock()
	dir := h.workspaceDirs[session.ID]
	h.sessionsMu.RUnlock()
	if dir == "" || !session.HasMessages() {
		return
	}
	if err := session.Save(dir); err != nil {
		debug.Log("acp", "failed to save session: %v", err)
	}
}

// ---- slash commands ----

// availableCommands is the session's slash-command list as the client shows
// it: the user's own commands, by name without the slash (the client adds
// it), each with a hint of what to type after the name.
func (h *Handler) availableCommands(session *Session) []AvailableCommand {
	rt := session.Runtime()
	if rt == nil || rt.commands == nil {
		return nil
	}
	userCommands := rt.commands.UserSlashCommands()
	names := make([]string, 0, len(userCommands))
	for name := range userCommands {
		names = append(names, name)
	}
	slices.Sort(names)

	out := make([]AvailableCommand, 0, len(names))
	for _, name := range names {
		cmd := userCommands[name]
		if cmd == nil {
			continue
		}
		out = append(out, AvailableCommand{
			Name:        name,
			Description: commandDescription(cmd),
			Input:       commandInput(cmd),
		})
	}
	return out
}

// commandDescription is what the client shows for a command: its own
// description, else what it is for, else its name (the schema requires one).
func commandDescription(cmd *commands.Command) string {
	if desc := strings.TrimSpace(cmd.Description); desc != "" {
		return desc
	}
	if when := strings.TrimSpace(cmd.WhenToUse); when != "" {
		return when
	}
	return cmd.Name
}

// commandInput describes what to type after the command's name, for a command
// that takes anything.
func commandInput(cmd *commands.Command) *UnstructuredCommandInput {
	hint := strings.TrimSpace(cmd.ArgumentHint)
	if hint == "" && !strings.Contains(cmd.Template, "$ARGS") {
		return nil
	}
	if hint == "" {
		hint = "arguments"
	}
	return &UnstructuredCommandInput{Hint: hint}
}

// notifyAvailableCommands sends the session's slash commands when they differ
// from what the client was last told. A session without any is told so only
// once it had some: an empty list at setup is no news.
func (h *Handler) notifyAvailableCommands(session *Session) {
	available := h.availableCommands(session)
	signature := commandsSignature(available)

	h.commandsMu.Lock()
	last, told := h.lastCommands[session.ID]
	if told && last == signature {
		h.commandsMu.Unlock()
		return
	}
	if !told && len(available) == 0 {
		h.commandsMu.Unlock()
		return
	}
	h.lastCommands[session.ID] = signature
	h.commandsMu.Unlock()

	if err := h.transport.WriteNotificationReliable("session/update", SessionUpdateParams{
		SessionID: session.ID,
		Update:    SessionUpdate{Type: UpdateAvailableCommands, AvailableCommands: available},
	}); err != nil {
		debug.Log("acp", "available_commands_update for session %s failed: %v", session.ID, err)
	}
}

// commandsSignature identifies a command list by what the client sees of it.
func commandsSignature(available []AvailableCommand) string {
	var sb strings.Builder
	for _, cmd := range available {
		sb.WriteString(cmd.Name)
		sb.WriteByte('\x00')
		sb.WriteString(cmd.Description)
		sb.WriteByte('\x00')
		if cmd.Input != nil {
			sb.WriteString(cmd.Input.Hint)
		}
		sb.WriteByte('\n')
	}
	return sb.String()
}

// skillWatchInterval is how often the sessions' skill directories are read
// again.
const skillWatchInterval = 5 * time.Second

// watchSkills keeps the sessions' slash commands current for as long as the
// process serves: a command file added or removed while the IDE is open shows
// up in the client's list without a restart.
func (h *Handler) watchSkills(ctx context.Context) {
	safego.Go("acp.handler.skillWatch", func() {
		ticker := time.NewTicker(skillWatchInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				h.refreshSkills()
			}
		}
	})
}

// refreshSkills reads every active session's skill directories again and
// tells the sessions whose command list changed.
func (h *Handler) refreshSkills() {
	h.sessionsMu.RLock()
	sessions := make([]*Session, 0, len(h.sessions))
	for _, session := range h.sessions {
		sessions = append(sessions, session)
	}
	h.sessionsMu.RUnlock()

	// Sessions of one directory share a manager: read it once.
	loaded := map[*commands.Manager]bool{}
	for _, session := range sessions {
		rt := session.Runtime()
		if rt == nil || rt.commands == nil {
			continue
		}
		if !loaded[rt.commands] {
			loaded[rt.commands] = true
			rt.commands.Reload()
		}
		h.notifyAvailableCommands(session)
	}
}
