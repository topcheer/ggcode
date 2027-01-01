package main

import (
	"fmt"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/version"
)

// Seat host parity, second closure (tui2 Room seat audit G4-G9 and G13,
// 2026-12-31). wireSeatHostOptions (peer_seat_wiring.go) hands a seat the hooks
// tui2SessionHooks shares with the home shell. The closures here are the rest of
// what the home shell sets (tui2_open.go) that a seat lacked, so its panel
// answered "... is not available in this session" for /forecast, /lang, /style,
// /notify, /impersonate and /connect while the very config file and backend they
// describe were the seat's own, and a seat's turn never rang the bell /notify
// had configured:
//
//   - the config-backed commands run over the seat's own backend and config
//     file (G7): the same closures the home shell sets, the same persistence;
//   - /connect hosts a tuiConnect over the seat's own config and agent (G4);
//   - a per-seat tui2Notifier follows the seat's turns and inbox (G9) and is
//     stopped with the seat;
//   - the Room host gets no editing prompts (G13): /commit, /init, /review and
//     /reflect went to an agent whose registry restrictRoomTools had stripped
//     of bash and every edit tool.
//
// /profiles, /workspaces (/ws), /stream and /pc are not wired here on purpose:
// they are process commands (fleet_ui.go processCommands) - the pickers restart
// the process like /restart, the live stream mirrors home's transcript, and the
// PrivateClaw bridge is the process's one adapter - so a seat forwards them to
// the home shell (G5, G6, G8).

// wireSeatExtraHooks sets those closures on opts: h is the process context the
// seat belongs to, s the seat whose runtime the hooks run over. It returns the
// seat's notifier: the turn and inbox hooks close over it, its Stop is
// registered on the seat's stops, and the tests swap its sink to watch a
// seat's turns. The call is the one line wireSeatHostOptions adds after its
// own hooks.
func wireSeatExtraHooks(opts *tui2.Options, h *peerHost, s *peerSeat) *tui2Notifier {
	if opts == nil || h == nil || s == nil || s.host != h {
		return nil
	}
	cfg, backend := s.cfg, s.backend
	// The config-backed commands, mirrored from the home shell (tui2_open.go
	// OnForecast ... OnImpersonateReport): the same text over this seat's
	// backend, the same writes to the same config file. /lang's shell half
	// (SetLanguage) is the shell's own (slash.go handleLanguageSlash), so the
	// seat panel re-translates itself exactly like the home panel.
	opts.OnForecast = func(string) string {
		info := backend.Info()
		return fmt.Sprintf("Usage forecast\nProvider: %s\nModel: %s\nMode: %s\nSession: %s\nNo quota forecast is available for this endpoint yet.",
			info.Vendor, info.Model, info.Mode, info.SessionID)
	}
	opts.OnLanguageChange = func(lang string) error {
		cfg.Language = lang
		if err := cfg.Save(); err != nil {
			return err
		}
		// "## Reply Language" is baked into the prompt: refresh it, as the
		// legacy TUI rebuilt the prompt after /lang.
		s.refreshPrompt()
		return nil
	}
	opts.OnStyleChange = func(style string) error {
		normalized := config.NormalizeOutputStyle(style)
		if normalized == "" && style != "" && style != "default" && style != "off" {
			return fmt.Errorf("unknown output style %q", style)
		}
		cfg.OutputStyle = normalized
		if err := cfg.Save(); err != nil {
			return err
		}
		// The output style guidance lives in the prompt: refresh it, as the
		// legacy TUI rebuilt the prompt after /style.
		s.refreshPrompt()
		return nil
	}
	opts.OnNotifyChange = func(arg string) (string, error) { return openTUINotifyChange(cfg, arg) }
	opts.OnImpersonateReport = func() string {
		info := backend.Info()
		return fmt.Sprintf("## Current identity\n\nProvider: %s\nModel: %s\nMode: %s\nSession: %s\n\n## Version\n\n%s\n\n## Custom headers\n\nNo custom impersonation headers are active in tui2. Use the model picker to test another provider/model without changing the saved default.", info.Vendor, info.Model, info.Mode, info.SessionID, version.Display())
	}
	// /connect over the seat's own config and agent: rows from the config the
	// seat runs on, saves through its setters (the same file home writes), a
	// key or URL edit re-syncs the seat's agent. No LAN hub: home's re-sync
	// advertises the new model as the process's (hub.SetModel), while a seat's
	// model is the roster's business (applyModelSwitch) and its identity is
	// never the process's - the rule /nick follows (peer_seat_wiring.go).
	connect := &tuiConnect{
		cfg:        cfg,
		ag:         s.ag,
		curSession: backend.Session,
		modelsChanged: func() {
			if sh := s.shell; sh != nil {
				sh.SetModelOptions(openTUIModelOptions(cfg))
			}
		},
	}
	opts.ConnectProvider = connect.infos
	opts.OnConnectSave = connect.save
	opts.OnConnectDelete = connect.remove
	opts.OnConnectDiscover = connect.discover
	opts.OnConnectDiscovered = connect.discovered
	// The completion bell / desktop notification and the delayed "input
	// needed" bell for this seat's turns and dialogs (tui2_notify.go), the
	// same notifier the home shell owns. The shell is resolved at call time:
	// the seat's is created after this wiring. The fleet update the seat
	// already had stays first; the notifier composes behind it, like on home.
	// Home's notifier never sees a seat's turn: OnTurnStart / OnTurnFinished
	// are the options of the shell that runs the turn (shell.go startTurn /
	// finishTurn), and the inbox hooks read the seat's own inbox store.
	notifier := newOpenTUINotifier(cfg, func() *tui2.Shell { return s.shell })
	prevStart, prevFinished := opts.OnTurnStart, opts.OnTurnFinished
	opts.OnTurnStart = func() {
		if prevStart != nil {
			prevStart()
		}
		notifier.TurnStarted()
	}
	opts.OnTurnFinished = func(failed, canceled bool) {
		if prevFinished != nil {
			prevFinished(failed, canceled)
		}
		notifier.TurnFinished(failed, canceled)
	}
	opts.OnInboxAdded, opts.OnInboxResolved = inboxNotifyHooks(notifier)
	s.stops = append(s.stops, notifier.Stop)
	// The Room host routes; it never edits or runs commands (restrictRoomTools
	// strips everything outside roomTools), so /commit, /init, /review and
	// /reflect would only start a turn that cannot act. Without the hooks the
	// panel says the command is not available here.
	if s.spec.Role == peers.RoleRoom {
		opts.OnInitProject, opts.OnCommitPrompt, opts.OnReviewPrompt, opts.OnReflect = nil, nil, nil, nil
	}
	return notifier
}
