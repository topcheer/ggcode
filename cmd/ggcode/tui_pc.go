package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/security"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tui2"
)

// pcBuiltinAdapter names the implicit PrivateClaw adapter (im.startPCAdapter);
// a persisted binding under it auto-starts the adapter on the next launch.
const pcBuiltinAdapter = "_pc_builtin"

// pcDefaultRelayHost is shown when no relay_base_url and no
// GGCODE_PC_RELAY_BASE_URL resolve (the builtin adapter has no config entry
// and dials that default).
const pcDefaultRelayHost = "relay.privateclaw.us"

// pcOpTimeout bounds one relay round trip: dial 30 s + provider_ready 10 s +
// request 30 s (internal/im/pc_relay_client.go), plus margin. CloseSession
// dials with its own background context and is not cancellable - the page's
// busy guard is what protects the UI there.
const pcOpTimeout = 80 * time.Second

// tuiPC hosts the /pc page (A9, S4#16 F8) over the existing PrivateClaw
// client (im.PCAdapterAPI). The page's hooks split along the UI goroutine:
// rows, the invite URI and the in-memory checks resolve here (snapshot +
// session list are memory only); every relay round trip (create / renew /
// close), the adapter start (which reads the session store) and the
// binding-store writes run in the blocking half the page executes off the UI
// thread, with the config snapshot taken here because the config has no lock.
// The invite URI is a credential (it embeds the session key): it is returned
// only to the QR dialog and never logged, toasted or stored by the host.
type tuiPC struct {
	cfg   *config.Config
	imMgr func() *im.Manager

	// startAdapter is the configured-adapter start ensure() goes through,
	// im.StartNamedAdapter when nil. It is the one seam the rollback's
	// restart-failure branch needs (F2 #6274 note 2): the production start
	// cannot be made to fail from outside - newPCAdapter never returns an
	// error, and StartNamedAdapter refuses only a muted or unconfigured
	// adapter, neither of which the bind path leaves by the time the rollback
	// re-runs ensure - so a test injects a failing starter for that one call.
	// The builtin path has no seam: StartPCAdapterOnly cannot fail once the
	// manager exists. Nil means the real start; unused costs one nil check.
	startAdapter func(context.Context, config.IMConfig, string, *im.Manager) error

	mu   sync.Mutex
	ctrl *im.AdapterController // the StartPCAdapterOnly controller, stopped with the runtime
}

func newTuiPC(cfg *config.Config, imMgr func() *im.Manager) *tuiPC {
	return &tuiPC{cfg: cfg, imMgr: imMgr}
}

func (p *tuiPC) manager() *im.Manager {
	if p == nil || p.imMgr == nil {
		return nil
	}
	return p.imMgr()
}

// stop ends the builtin adapter controller the page may have started. The
// legacy /pc dropped it (the adapter outlived the panel for no reason); here
// it is deferred with the runtime. It is idempotent.
func (p *tuiPC) stop() {
	if p == nil {
		return
	}
	p.mu.Lock()
	ctrl := p.ctrl
	p.ctrl = nil
	p.mu.Unlock()
	if ctrl != nil {
		ctrl.Stop()
	}
}

func (p *tuiPC) setController(ctrl *im.AdapterController) {
	p.mu.Lock()
	old := p.ctrl
	p.ctrl = ctrl
	p.mu.Unlock()
	if old != nil && old != ctrl {
		old.Stop()
	}
}

// The Options hooks. Each is nil without an IM runtime so the page reports
// unavailability instead of opening a list it could not act on.
func (p *tuiPC) provider() func() tui2.PCInfo {
	if p.manager() == nil {
		return nil
	}
	return p.infos
}

func (p *tuiPC) inviteHook() func(string) (string, error) {
	if p.manager() == nil {
		return nil
	}
	return p.invite
}

func (p *tuiPC) actionHook() func(string, tui2.PCRequest) (func() (tui2.PCResult, error), error) {
	if p.manager() == nil {
		return nil
	}
	return p.action
}

func (p *tuiPC) doneHook() func(string, tui2.PCRequest, tui2.PCResult, error) error {
	if p.manager() == nil {
		return nil
	}
	return p.done
}

// pcConfiguredName is the enabled privateclaw adapter entry, if any (sorted so
// two entries resolve the same way every time). It reads the config, so it
// runs on the UI goroutine.
func (p *tuiPC) configuredName() string {
	if p.cfg == nil {
		return ""
	}
	names := make([]string, 0, len(p.cfg.IM.Adapters))
	for name, acfg := range p.cfg.IM.Adapters {
		if acfg.Enabled && strings.EqualFold(strings.TrimSpace(acfg.Platform), string(im.PlatformPrivateClaw)) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

// pcRunningAdapterName names the PrivateClaw adapter that is up: the manager
// records "disconnected" when it stops one, so any other state is live.
func pcRunningAdapterName(mgr *im.Manager) string {
	if mgr == nil {
		return ""
	}
	for _, st := range mgr.Snapshot().Adapters {
		if st.Platform == im.PlatformPrivateClaw && st.Name != "" && st.Status != "disconnected" {
			return st.Name
		}
	}
	return ""
}

// adapterName is the adapter a binding names: the running one, else the
// configured entry, else the builtin (the legacy pcAdapterName rule). It
// reads the config, so it runs on the UI goroutine.
func (p *tuiPC) adapterName() string {
	if name := pcRunningAdapterName(p.manager()); name != "" {
		return name
	}
	if name := p.configuredName(); name != "" {
		return name
	}
	return pcBuiltinAdapter
}

// relayHost is the relay the adapter dials, host only, for the status line
// (extra.relay_base_url, its relay_url alias, else the GGCODE_PC_RELAY_BASE_URL
// override of the builtin default - the one the builtin adapter dials).
func (p *tuiPC) relayHost() string {
	raw := ""
	if p.cfg != nil {
		if acfg, ok := p.cfg.IM.Adapters[p.configuredName()]; ok {
			for _, key := range []string{"relay_base_url", "relay_url"} {
				if v, ok := acfg.Extra[key]; ok {
					if s := strings.TrimSpace(fmt.Sprint(v)); s != "" {
						raw = s
						break
					}
				}
			}
		}
	}
	if raw == "" {
		raw = im.PCRelayBaseURLOverride()
	}
	return pcRelayDisplayHost(raw)
}

// pcRelayDisplayHost reduces a relay base URL to its host (scheme, path and
// any credentials dropped); the default host when nothing resolves.
func pcRelayDisplayHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return pcDefaultRelayHost
	}
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return u.Hostname()
	}
	return raw
}

// pcBindingPointsAt reports whether the adapter's binding selects session id
// (the adapter resolves TargetID first and ChannelID as the fallback).
func pcBindingPointsAt(snap im.StatusSnapshot, adapter, id string) bool {
	for _, b := range snap.CurrentBindings {
		if b.Adapter == adapter && (b.TargetID == id || b.ChannelID == id) {
			return true
		}
	}
	return false
}

// pcUnbindSession clears the session selection of the adapter's binding while
// the adapter stays bound to the workspace (the binding keeps autostarting
// it). ClearChannelByAdapter alone would not do: it leaves TargetID, which
// the adapter resolves first. With no session bound the manager cannot
// re-bind, so the channel-only clear is the fallback.
func pcUnbindSession(mgr *im.Manager, adapter string) error {
	_, err := mgr.BindChannel(im.ChannelBinding{Platform: im.PlatformPrivateClaw, Adapter: adapter})
	if err == nil {
		return nil
	}
	if !errors.Is(err, im.ErrNoSessionBound) {
		return err
	}
	if err := mgr.ClearChannelByAdapter(adapter); err != nil && !errors.Is(err, im.ErrNoChannelBound) {
		return err
	}
	return nil
}

// infos is the page's snapshot: the adapter state from the IM runtime and the
// session list from the adapter's memory. No key, no invite.
func (p *tuiPC) infos() tui2.PCInfo {
	mgr := p.manager()
	if mgr == nil {
		return tui2.PCInfo{Status: "not running", Relay: p.relayHost()}
	}
	snap := mgr.Snapshot()
	name := p.adapterName()
	info := tui2.PCInfo{Adapter: name, Relay: p.relayHost(), Status: "not running"}
	for _, st := range snap.Adapters {
		if st.Platform == im.PlatformPrivateClaw && st.Name == name {
			info.Adapter = st.Name
			info.Status = strings.TrimSpace(st.Status)
			// The contract (backend.go PCInfo.LastError): redacted by the host.
			info.LastError = security.RedactForDisplay(st.LastError)
			break
		}
	}
	if info.Status == "" {
		info.Status = "not running"
	}
	adapter := mgr.PCAdapter()
	if adapter == nil {
		return info
	}
	now := time.Now()
	for _, s := range adapter.ListSessions() {
		info.Sessions = append(info.Sessions, tui2.PCSessionRow{
			SessionID: s.SessionID, Label: s.Label, State: s.State, GroupMode: s.GroupMode,
			ParticipantCount: s.ParticipantCount, ExpiresAt: s.ExpiresAt, Expired: now.After(s.ExpiresAt),
			Bound: pcBindingPointsAt(snap, info.Adapter, s.SessionID),
		})
	}
	// Newest expiry first (a renewal bumps it); ids break ties so the list
	// does not reshuffle between refreshes (sync.Map order is random).
	sort.Slice(info.Sessions, func(i, j int) bool {
		if !info.Sessions[i].ExpiresAt.Equal(info.Sessions[j].ExpiresAt) {
			return info.Sessions[i].ExpiresAt.After(info.Sessions[j].ExpiresAt)
		}
		return info.Sessions[i].SessionID < info.Sessions[j].SessionID
	})
	return info
}

// invite resolves a session's invite URI in memory (GetInviteURI) on the UI
// goroutine. The URI is returned to the page for the QR dialog only.
func (p *tuiPC) invite(sessionID string) (string, error) {
	mgr := p.manager()
	if mgr == nil {
		return "", errors.New("IM runtime unavailable")
	}
	adapter := mgr.PCAdapter()
	if adapter == nil {
		return "", errors.New("PrivateClaw adapter is not running")
	}
	return adapter.GetInviteURI(sessionID)
}

// action is the UI-goroutine half of an operation: in-memory validation (the
// session exists, a bind has an active session) and the config snapshot. The
// returned closure carries the relay round trip / binding-store write and
// runs off the UI thread; its error is the client's, for the page to map.
func (p *tuiPC) action(op string, req tui2.PCRequest) (func() (tui2.PCResult, error), error) {
	mgr := p.manager()
	if mgr == nil {
		return nil, &tui2.PCRefusal{Reason: "PrivateClaw is unavailable in this session"}
	}
	if p.cfg == nil {
		return nil, &tui2.PCRefusal{Reason: "PrivateClaw is unavailable in this session"}
	}
	imCfg := p.cfg.IMSnapshot()
	snap := mgr.Snapshot()
	adapter := mgr.PCAdapter()
	configured := p.configuredName()
	name := p.adapterName()
	switch op {
	case "create":
		label := strings.TrimSpace(req.Label)
		return func() (tui2.PCResult, error) {
			ctx, cancel := context.WithTimeout(context.Background(), pcOpTimeout)
			defer cancel()
			a, _, err := p.ensure(ctx, imCfg, configured)
			if err != nil {
				return tui2.PCResult{}, err
			}
			invite, id, err := a.CreateSession(ctx, label, req.Group)
			if err != nil {
				return tui2.PCResult{}, err
			}
			res := tui2.PCResult{SessionID: id}
			if invite != nil {
				// The invite embeds the session key: it goes to the QR
				// dialog and nowhere else (no log, no toast).
				if uri, err := im.PCEncodeInviteToURI(*invite); err == nil {
					res.InviteURI = uri
				} else {
					debug.Log("tui2-pc", "create: encode invite: %v", err)
				}
			}
			return res, nil
		}, nil
	case "renew", "close":
		if adapter == nil || req.SessionID == "" {
			return nil, &tui2.PCRefusal{Reason: "Session not found: it may have been closed."}
		}
		if _, ok := adapter.GetSession(req.SessionID); !ok {
			return nil, &tui2.PCRefusal{Reason: "Session not found: it may have been closed."}
		}
		return func() (tui2.PCResult, error) {
			ctx, cancel := context.WithTimeout(context.Background(), pcOpTimeout)
			defer cancel()
			a, _, err := p.ensure(ctx, imCfg, configured)
			if err != nil {
				return tui2.PCResult{}, err
			}
			if op == "close" {
				// CloseSession dials on its own context: when the relay
				// cannot be reached it returns before touching the local
				// session (kept, still listed); once connected it drops the
				// local session and reports the relay's answer as the error.
				return tui2.PCResult{SessionID: req.SessionID}, a.CloseSession(req.SessionID)
			}
			if err := a.RenewSession(ctx, req.SessionID); err != nil {
				return tui2.PCResult{}, err
			}
			return tui2.PCResult{SessionID: req.SessionID}, nil
		}, nil
	case "bind", "unbind":
		if snap.ActiveSession == nil {
			return nil, &tui2.PCRefusal{Reason: "No active session - open a session first"}
		}
		workspace := snap.ActiveSession.Workspace
		if op == "bind" && (adapter == nil || req.SessionID == "") {
			return nil, &tui2.PCRefusal{Reason: "Session not found: it may have been closed."}
		}
		return func() (tui2.PCResult, error) {
			ctx, cancel := context.WithTimeout(context.Background(), pcOpTimeout)
			defer cancel()
			adapterName := name
			if op == "bind" {
				_, resolved, err := p.ensure(ctx, imCfg, configured)
				if err != nil {
					return tui2.PCResult{}, err
				}
				adapterName = resolved
				// The adapter is bound to the workspace first (the /im bind
				// rule: the binding auto-starts it on later launches), then
				// the session is selected on it. A binding THIS workspace did
				// not have before is this bind's to undo: when the session
				// write fails the adapter must not stay bound to the workspace
				// with no session (L2b d3). A binding this workspace already
				// had predates the bind and stays. The guard is per workspace,
				// not per adapter (F1 NB1): AdapterBindings lists every
				// workspace's row of the adapter, and BindExclusive replaces
				// another workspace's row with this one, so an adapter-global
				// guard would skip the rollback exactly when the adapter was
				// bound elsewhere and leave this workspace's session-less row
				// behind.
				//
				// What the rollback cannot do is put that other workspace's row
				// back (F2 #6274 note 4; a documented limit, see the Binding
				// section of docs/guide/privateclaw.md): BindExclusive removed it
				// before the session write ran and UnbindAdapter has no copy. A
				// faithful restore needs a verbatim snapshot/restore manager API:
				// BindChannel would claim the row's LastSessionID for this session
				// and bind it into this session's in-memory map, and
				// BindAdapterToWorkspace drops the session selection. The user
				// re-binds in the other workspace.
				hadBinding := pcBindingNamesWorkspace(mgr.AdapterBindings(adapterName), workspace)
				if err := mgr.BindAdapterToWorkspace(adapterName, workspace); err != nil {
					return tui2.PCResult{}, fmt.Errorf("bind adapter: %w", err)
				}
				if _, err := mgr.BindChannel(im.ChannelBinding{
					Platform: im.PlatformPrivateClaw, Adapter: adapterName, TargetID: req.SessionID, ChannelID: req.SessionID,
				}); err != nil {
					berr := fmt.Errorf("bind session: %w", err)
					if !hadBinding {
						// A failed rollback is part of what the user must know (F1
						// NB3): which step failed decides what may be left behind
						// (F2 #6274 note 2, pcRollbackError.Sentence). The session
						// write stays the main message.
						if rerr := p.rollbackBind(ctx, imCfg, configured, adapterName); rerr != nil {
							berr = fmt.Errorf("%w; %s: %w", berr, rerr.Sentence(), rerr)
						}
					}
					return tui2.PCResult{}, berr
				}
				// An unmute failure keeps reporting "Bind failed" (owner
				// decision, L2b d3): the session is bound, but the adapter
				// stayed muted, so the user does not read it as a success.
				if mgr.IsMuted(adapterName) {
					if err := mgr.UnmuteBinding(adapterName); err != nil {
						return tui2.PCResult{}, fmt.Errorf("unmute: %w", err)
					}
				}
				return tui2.PCResult{SessionID: req.SessionID}, nil
			}
			// Unbind clears the session selection; the adapter stays bound to
			// the workspace so it keeps autostarting.
			if err := pcUnbindSession(mgr, adapterName); err != nil {
				return tui2.PCResult{}, fmt.Errorf("unbind: %w", err)
			}
			return tui2.PCResult{SessionID: req.SessionID}, nil
		}, nil
	}
	return nil, fmt.Errorf("unsupported /pc operation %q", op)
}

// rollbackBind undoes the workspace binding a failed bind created (L2b d3).
// UnbindAdapter deletes every binding of the adapter - which is why action
// only calls it for a binding the bind itself made - and stops the adapter,
// so the adapter is brought back the way the bind found it: running and
// unbound, its sessions reloaded from the store, so the page keeps its rows
// and the user can retry. By the time it runs only this workspace's row
// exists (BindExclusive replaced any other workspace's), so the other
// workspace's binding is not among what it can restore (F2 #6274 note 4).
// A failure on either step is logged and returned
// (F1 NB3) as a pcRollbackError naming the step, so the caller folds it into
// the bind error with the sentence that step warrants; nil when both took.
func (p *tuiPC) rollbackBind(ctx context.Context, imCfg config.IMConfig, configured, adapterName string) *pcRollbackError {
	uerr := p.manager().UnbindAdapter(adapterName)
	if uerr != nil {
		debug.Log("tui2-pc", "bind %s: rolling back the workspace binding failed: %v", adapterName, uerr)
	} else {
		debug.Log("tui2-pc", "bind %s: session write failed, workspace binding rolled back", adapterName)
	}
	_, _, rerr := p.ensure(ctx, imCfg, configured)
	if rerr != nil {
		debug.Log("tui2-pc", "bind %s: restarting the adapter after the rollback failed: %v", adapterName, rerr)
	}
	if uerr == nil && rerr == nil {
		return nil
	}
	return &pcRollbackError{unbind: uerr, restart: rerr}
}

// pcRollbackError is a failed rollbackBind: which of its two steps failed,
// and what that leaves behind (F2 #6274 note 2). The two steps fail in
// different states, so one generic "the rollback failed" sentence hid which
// one the user was in:
//
//   - unbind: UnbindAdapter returns on the first failed store Delete before
//     stopAdapter runs (internal/im/runtime_bindings.go UnbindAdapter), so the
//     rows are still there and the adapter is still up - it may stay bound to
//     this workspace, session-less.
//
//   - restart: the unbind took (rows gone, adapter stopped) and the re-run
//     ensure could not start the adapter - it is unbound and stopped.
//
//   - both: only reachable when the adapter went away between the two steps
//     (a refused Delete leaves it running, and ensure then returns it); the
//     sentence names both facts - the rows may still be there, the adapter
//     is stopped.
//
// Error keeps the "unbind adapter: ...; restart adapter: ..." text the bind
// error has ended with since NB3, and Unwrap exposes both causes to
// errors.Is / As.
type pcRollbackError struct {
	unbind  error // UnbindAdapter's failure: rows and adapter left as they were
	restart error // the re-run ensure()'s failure: unbound, and not running
}

func (e *pcRollbackError) Error() string {
	switch {
	case e.unbind != nil && e.restart != nil:
		return fmt.Sprintf("unbind adapter: %v; restart adapter: %v", e.unbind, e.restart)
	case e.unbind != nil:
		return fmt.Sprintf("unbind adapter: %v", e.unbind)
	default:
		return fmt.Sprintf("restart adapter: %v", e.restart)
	}
}

// Unwrap exposes every failed step's cause to errors.Is / As.
func (e *pcRollbackError) Unwrap() []error {
	var out []error
	if e.unbind != nil {
		out = append(out, e.unbind)
	}
	if e.restart != nil {
		out = append(out, e.restart)
	}
	return out
}

// Sentence names what the failed step left behind, for the bind error after
// the session write's own message. Every restart-failure path leaves the
// adapter stopped (F3 #6280 note 1): UnbindAdapter stopped it before the
// re-run ensure, and ensure cannot fail with an adapter running (a running
// adapter is returned as is, a refused start leaves none), so the sentence
// states the fact rather than hedging over it.
func (e *pcRollbackError) Sentence() string {
	switch {
	case e.unbind != nil && e.restart != nil:
		return "rolling back the workspace binding failed and the adapter was not restarted: it may stay bound to this workspace and is stopped"
	case e.unbind != nil:
		return "rolling back the workspace binding failed, the adapter may stay bound to this workspace"
	default:
		return "the workspace binding was rolled back but the adapter was not restarted: it is unbound and stopped"
	}
}

// pcBindingNamesWorkspace reports whether rows - AdapterBindings' output, the
// workspaces an adapter is bound to - names workspace. Both sides go through
// session.NormalizeWorkspacePath, the normalizer BindAdapterToWorkspace stores
// the row with (trim, symlinks resolved, cleaned): the comparison ListByWorkspace
// makes, so a session workspace that differs from the stored row only by a
// symlink or a trailing separator still counts as this workspace's binding.
func pcBindingNamesWorkspace(rows []string, workspace string) bool {
	want := session.NormalizeWorkspacePath(workspace)
	for _, row := range rows {
		if session.NormalizeWorkspacePath(row) == want {
			return true
		}
	}
	return false
}

// done is the UI-goroutine finish: after a close the workspace must stop
// pointing at the closed session even when the relay call failed - whether the
// client dropped the local session (relay answered with an error) or kept it
// (relay unreachable); the legacy page left the binding dangling. Other
// operations need nothing beyond the blocking half.
func (p *tuiPC) done(op string, req tui2.PCRequest, res tui2.PCResult, err error) error {
	if op != "close" {
		return nil
	}
	mgr := p.manager()
	if mgr == nil {
		return nil
	}
	name := p.adapterName()
	if !pcBindingPointsAt(mgr.Snapshot(), name, req.SessionID) {
		return nil
	}
	if uerr := pcUnbindSession(mgr, name); uerr != nil {
		debug.Log("tui2-pc", "close %s: unbind after close: %v", pcShortIDForLog(req.SessionID), uerr)
		if err == nil {
			return uerr
		}
		return nil
	}
	debug.Log("tui2-pc", "close %s: workspace unbound", pcShortIDForLog(req.SessionID))
	return nil
}

// ensure returns the running PrivateClaw adapter, starting it when none is:
// the configured entry through StartNamedAdapter (startPCAdapter skips when an
// explicit privateclaw adapter exists, so the legacy page's
// StartPCAdapterOnly-only path failed on a configured-but-unbound adapter),
// else the builtin - whose controller is kept and stopped with the runtime.
// It dials nothing (the start is lazy) but reads the session store, so it
// runs off the UI goroutine. The returned name is what a binding must use.
func (p *tuiPC) ensure(ctx context.Context, imCfg config.IMConfig, configured string) (im.PCAdapterAPI, string, error) {
	mgr := p.manager()
	if mgr == nil {
		return nil, "", errors.New("IM runtime unavailable")
	}
	if a := mgr.PCAdapter(); a != nil {
		name := pcRunningAdapterName(mgr)
		if name == "" {
			name = configured
			if name == "" {
				name = pcBuiltinAdapter
			}
		}
		return a, name, nil
	}
	started := configured
	if configured != "" {
		start := p.startAdapter
		if start == nil {
			start = im.StartNamedAdapter
		}
		if err := start(ctx, imCfg, configured, mgr); err != nil {
			return nil, "", fmt.Errorf("start adapter %q: %w", configured, err)
		}
	} else {
		ctrl, err := im.StartPCAdapterOnly(ctx, imCfg, mgr)
		if err != nil {
			return nil, "", fmt.Errorf("start adapter: %w", err)
		}
		p.setController(ctrl)
		started = pcBuiltinAdapter
	}
	a := mgr.PCAdapter()
	if a == nil {
		return nil, "", errors.New("PrivateClaw adapter did not start")
	}
	return a, started, nil
}

func pcShortIDForLog(id string) string {
	r := []rune(strings.TrimSpace(id))
	if len(r) > 12 {
		r = r[:12]
	}
	return string(r)
}
