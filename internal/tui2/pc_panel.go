package tui2

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/widgets"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/qrcode"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/security"
)

// The /pc page (A9, S4#16 F8): PrivateClaw is an in-process IM adapter that
// speaks a WebSocket relay, so the page manages relay sessions - list, create,
// invite QR, renew, close (confirm) and bind the workspace to a session - over
// the existing client through the PCProvider / OnPCInvite / OnPCAction /
// OnPCDone contract. The invite URI embeds the session key: it is a
// credential that exists only in PCResult and is shown only inside the QR
// dialog, never in a row, a toast, the status line or a log.

// The /pc operations (PCRequest.Op).
const (
	pcOpCreate = "create"
	pcOpRenew  = "renew"
	pcOpClose  = "close"
	pcOpBind   = "bind"
	pcOpUnbind = "unbind"
	pcOpInvite = "invite" // OnPCInvite only; never an OnPCAction op
)

// pcPollInterval re-reads the host snapshot (memory only) so state,
// participants and expiry stay live while the page is open, like the legacy
// panel's refresh, without any network call.
const pcPollInterval = 3 * time.Second

// pcShortLen is the session id length shown in rows and toasts (the legacy
// shortSessionID): enough to tell sessions apart, short enough for a row.
const pcShortLen = 12

// PCRefusal is a host's reasoned "no" to a /pc action - no active session for
// a bind, the session is gone, no IM runtime. pcSafeError shows its text as a
// catalog key, verbatim: the provider mapping would replace it with "Request
// failed. Please retry shortly" and drop the reason that says what to do.
type PCRefusal struct{ Reason string }

func (e *PCRefusal) Error() string { return e.Reason }

// pcScrubInvite removes any invite URI a relay error may have echoed: the
// payload embeds the session key and must not reach the screen through an
// error line.
func pcScrubInvite(msg string) string {
	if !strings.Contains(msg, "privateclaw://") {
		return msg
	}
	// Cut everything from the scheme to the next space: the replacer above
	// only marks the start, the payload itself is dropped here.
	var b strings.Builder
	for {
		i := strings.Index(msg, "privateclaw://")
		if i < 0 {
			b.WriteString(msg)
			break
		}
		b.WriteString(msg[:i])
		b.WriteString("privateclaw://\u2026")
		msg = msg[i+len("privateclaw://"):]
		if j := strings.IndexAny(msg, " \t\n"); j >= 0 {
			msg = msg[j:]
		} else {
			msg = ""
		}
	}
	return b.String()
}

// pcSafeError is the only way a host / relay error of the /pc page reaches the
// screen (the connectSafeError pattern): the friendly mapping with the raw
// tail dropped (a relay may echo anything, the invite payload included),
// redacted. A *PCRefusal is the host's own sentence and is shown as written.
func (s *Shell) pcSafeError(op string, err error) string {
	if err == nil {
		return ""
	}
	var refusal *PCRefusal
	if errors.As(err, &refusal) && refusal != nil {
		debug.Log("tui2-pc", "%s refused", op)
		return security.RedactForDisplay(strings.TrimSpace(s.trUI(refusal.Reason)))
	}
	debug.Log("tui2-pc", "%s failed", op)
	msg := s.userFacingError(err)
	for _, mark := range connectRawErrorMarks {
		if i := strings.Index(msg, mark); i >= 0 {
			msg = msg[:i]
			break
		}
	}
	return security.RedactForDisplay(strings.TrimSpace(pcScrubInvite(msg)))
}

// pcUnbindDetail is a host error's own text as written - the close warning's
// unbind error and the bind failure's sentence: the error is the host's (a
// binding-store write, an adapter start), not a relay's, so the sentence is
// shown as written - redacted and scrubbed of invite material - instead of the
// generic friendly mapping that hid what went wrong (L2b N1, F1 NB3).
func (s *Shell) pcUnbindDetail(err error) string {
	if err == nil {
		return ""
	}
	return security.RedactForDisplay(strings.TrimSpace(pcScrubInvite(err.Error())))
}

func pcShortID(id string) string {
	r := []rune(strings.TrimSpace(id))
	if len(r) <= pcShortLen {
		return string(r)
	}
	return string(r[:pcShortLen])
}

// pcGlyph is the row marker by session state: filled for active, half for a
// session still waiting for its first app, hollow for expired and for any
// state the page does not know (it must never claim a working session).
func pcGlyph(row PCSessionRow) string {
	if row.Expired {
		return "\u25cb"
	}
	switch row.State {
	case "active":
		return "\u25cf"
	case "awaiting_hello":
		return "\u25d0"
	}
	return "\u25cb"
}

// pcRowTitle is the row's name: the label (or "(unnamed)") and the short id.
func (s *Shell) pcRowTitle(row PCSessionRow) string {
	return s.pcName(row.Label, row.SessionID) + " \u00b7 " + pcShortID(row.SessionID)
}

// pcName is the label a toast names a session by.
func (s *Shell) pcName(label, id string) string {
	if label = strings.TrimSpace(label); label != "" {
		return label
	}
	return s.trUI("(unnamed)")
}

// pcMode is "1:1" or "group session"; "1:1" is language-neutral.
func (s *Shell) pcMode(group bool) string {
	if group {
		return s.trUI("group session")
	}
	return "1:1"
}

func pcExpiryText(s *Shell, row PCSessionRow) string {
	if row.Expired {
		return s.trUI("expired")
	}
	if row.ExpiresAt.IsZero() {
		return ""
	}
	return fmt.Sprintf(s.trUI("expires %s"), row.ExpiresAt.Local().Format("2006-01-02 15:04"))
}

// pcItem is one list row: "glyph label · short id" with the description
// "mode · N participants · expires … · bound". Nothing here can carry the
// invite: PCSessionRow has no key or URI field.
func (s *Shell) pcItem(row PCSessionRow) widgets.SelectItem {
	parts := []string{s.pcMode(row.GroupMode), fmt.Sprintf(s.trUI("%d participants"), row.ParticipantCount)}
	if exp := pcExpiryText(s, row); exp != "" {
		parts = append(parts, exp)
	}
	if row.Bound {
		parts = append(parts, s.trUI("bound"))
	}
	return widgets.SelectItem{
		ID:          row.SessionID,
		Label:       pcGlyph(row) + " " + s.pcRowTitle(row),
		Description: strings.Join(parts, " \u00b7 "),
	}
}

func pcHaystack(row PCSessionRow) string {
	mode := "1:1"
	if row.GroupMode {
		mode = "group"
	}
	return strings.ToLower(strings.Join([]string{row.SessionID, row.Label, row.State, mode}, " "))
}

// pcDetail renders the Markdown detail pane. The session id is an identifier,
// not a credential (the invite payload carries the key) and is shown in full
// so it can be matched against `ggcode im` output.
func (s *Shell) pcDetail(row PCSessionRow) string {
	state := s.trUI(row.State)
	if row.Expired {
		state += " \u00b7 " + s.trUI("expired")
	}
	expiry := s.trUI("expired")
	if !row.Expired && !row.ExpiresAt.IsZero() {
		expiry = row.ExpiresAt.Local().Format("2006-01-02 15:04")
	}
	binding := s.trUI("not bound")
	if row.Bound {
		binding = s.trUI("bound to this workspace")
	}
	var b strings.Builder
	b.WriteString("**" + s.trUI("Session") + "**: " + row.SessionID + "\n")
	b.WriteString("**" + s.trUI("Label") + "**: " + s.pcName(row.Label, row.SessionID) + "\n")
	b.WriteString("**" + s.trUI("State") + "**: " + state + "\n")
	b.WriteString("**" + s.trUI("Mode") + "**: " + s.pcMode(row.GroupMode) + "\n")
	b.WriteString("**" + s.trUI("Participants") + "**: " + fmt.Sprintf("%d", row.ParticipantCount) + "\n")
	b.WriteString("**" + s.trUI("Expires") + "**: " + expiry + "\n")
	b.WriteString("**" + s.trUI("Binding") + "**: " + binding + "\n")
	return b.String()
}

// pcRelayLine is the adapter status shown once in the dialog title: the relay
// host and the adapter state from the IM snapshot.
func (s *Shell) pcRelayLine(info PCInfo) string {
	relay := strings.TrimSpace(info.Relay)
	if relay == "" {
		relay = "relay.privateclaw.us"
	}
	status := strings.TrimSpace(info.Status)
	if status == "" {
		status = "not running"
	}
	status = s.trUI(status)
	if info.Status == "error" && strings.TrimSpace(info.LastError) != "" {
		status += ": " + compactOneLine(pcScrubInvite(info.LastError), 48)
	}
	return fmt.Sprintf(s.trUI("Relay %s"), compactOneLine(relay, 36)) + " \u00b7 " + status
}

// OpenPC opens the /pc page: one row per PrivateClaw relay session.
func (s *Shell) OpenPC() {
	s.openPCSelecting("")
}

// openPCSelecting opens the page with one row selected (after a create or an
// action the list reopens on that row). An open panel is refreshed in place.
func (s *Shell) openPCSelecting(selectID string) {
	if s.pcPanel != nil {
		// Refresh first: a row created by the action is not in the stale
		// items, so selecting before the re-read would miss it (#6240 review).
		s.pcPanel.refresh(true)
		if selectID != "" {
			s.pcPanel.selectByID(selectID)
		}
		s.pcSyncTitle()
		return
	}
	if s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	if s.opts.PCProvider == nil {
		s.toast(s.trUI("PrivateClaw is unavailable in this session"), s.theme.Warning)
		return
	}
	// Rows are re-read from the host on every refresh and every poll; nothing
	// is captured here.
	fresh := s.pcInfo
	reopen := func(id string) {
		s.ui(func() { s.openPCSelecting(id) })
	}
	s.pcPanel = s.openListPanel(listPanelConfig{
		ID:          "pc.panel",
		Title:       s.trUI("PrivateClaw sessions"),
		ListTitle:   s.trUI("Sessions"),
		Placeholder: s.trUI("Filter sessions by label or id\u2026"),
		Width:       96,
		LeftWidth:   &pcLeftWidth,
		SelectedID:  selectID,
		Items: func(q string) []widgets.SelectItem {
			return s.pcItems(fresh(), q)
		},
		DetailMarkdown: func(pl *listPanelState, idx int) string {
			row, ok := s.pcRowFor(fresh(), pl)
			if !ok {
				return ""
			}
			return s.pcDetail(row)
		},
		Poll:         func(*listPanelState) bool { s.pcSyncTitle(); return true },
		PollInterval: pcPollInterval,
		Hint:         s.pcHint,
		OnSelect: func(pl *listPanelState, item widgets.SelectItem, _ int) {
			if row, ok := s.pcRowFor(fresh(), pl); ok {
				s.pcActivate(row, reopen)
			}
		},
		OnKey: func(pl *listPanelState, ev *core.KeyEvent) bool {
			return s.pcPanelKey(fresh(), pl, ev, reopen)
		},
		OnClose: func() { s.pcPanel = nil },
		Actions: s.pcActions(reopen),
	})
	s.pcSyncTitle()
}

// pcLeftWidth gives the list pane the /connect split so a label, its short id
// and the status line stay readable.
var pcLeftWidth = core.Percent(46)

// pcInfo is the current host snapshot ("not running" without a provider).
func (s *Shell) pcInfo() PCInfo {
	if s.opts.PCProvider == nil {
		return PCInfo{Status: "not running"}
	}
	return s.opts.PCProvider()
}

// pcSyncTitle keeps the adapter status live in the dialog title across polls
// (the title bar is the one row wide enough for the relay host and state).
func (s *Shell) pcSyncTitle() {
	if s.pcPanel == nil || s.pcPanel.dlg == nil {
		return
	}
	s.pcPanel.dlg.Title.SetText(s.trUI("PrivateClaw sessions") + " \u00b7 " + s.pcRelayLine(s.pcInfo()))
}

// pcBusyRefusal reports the busy guard for the keys that would open a dialog
// or start an operation; it returns true when the user was refused.
func (s *Shell) pcBusyRefusal() bool {
	if !s.pcBusy {
		return false
	}
	s.toast(s.trUI("PrivateClaw operation already in progress"), s.theme.Warning)
	return true
}

func (s *Shell) pcItems(info PCInfo, q string) []widgets.SelectItem {
	q = strings.ToLower(strings.TrimSpace(q))
	items := make([]widgets.SelectItem, 0, len(info.Sessions))
	for _, row := range info.Sessions {
		if q != "" && !strings.Contains(pcHaystack(row), q) {
			continue
		}
		items = append(items, s.pcItem(row))
	}
	return items
}

// pcRowFor resolves the selected row back to its PCSessionRow.
func (s *Shell) pcRowFor(info PCInfo, pl *listPanelState) (PCSessionRow, bool) {
	item, ok := pl.selected()
	if !ok {
		return PCSessionRow{}, false
	}
	for _, row := range info.Sessions {
		if row.SessionID == item.ID {
			return row, true
		}
	}
	return PCSessionRow{}, false
}

func (s *Shell) pcHint(n int) string {
	if n == 0 {
		return s.trUI("no matching sessions") + " \u00b7 " + s.trUI("tab list") + " \u00b7 " + s.trUI("n new") + " \u00b7 " + s.trUI("esc close")
	}
	// One row of the 96-col dialog; the letter keys need the list focused
	// (Tab), and the refresh stays in the panel's key list (Ctrl+F).
	return strings.Join([]string{
		fmt.Sprintf(s.trUI("%d sessions"), n), s.trUI("tab list"),
		s.trUI("enter bind"), s.trUI("n new"), s.trUI("q invite"), s.trUI("R renew"),
		s.trUI("x close"), s.trUI("esc close"),
	}, " \u00b7 ")
}

// pcActivate is enter on a row: bind the workspace to an unbound session, or
// ask before unbinding a bound one.
func (s *Shell) pcActivate(row PCSessionRow, reopen func(string)) {
	if row.Bound {
		s.pcConfirmUnbind(row, reopen)
		return
	}
	if s.pcBusyRefusal() {
		return
	}
	s.pcRun(pcOpBind, row, reopen)
}

// pcPanelKey handles the single-key actions of the /pc list; like /connect
// they only fire while the filter input is not focused.
func (s *Shell) pcPanelKey(info PCInfo, pl *listPanelState, ev *core.KeyEvent, reopen func(string)) bool {
	if ev.Key != core.KeyRune || ev.Mods != 0 || s.app.Focused() == pl.filter.Node {
		return false
	}
	if ev.Rune == 'n' || ev.Rune == 'N' {
		s.openPCForm(reopen)
		return true
	}
	if ev.Rune == 'r' {
		pl.refresh(true)
		s.pcSyncTitle()
		return true
	}
	row, ok := s.pcRowFor(info, pl)
	if !ok {
		return false
	}
	switch ev.Rune {
	case 'q', 'Q':
		s.pcShowInvite(row)
	case 'R':
		s.pcRun(pcOpRenew, row, reopen)
	case 'x', 'X':
		s.pcConfirmClose(row, reopen)
	default:
		return false
	}
	return true
}

func (s *Shell) pcActions(reopen func(string)) []listPanelAction {
	selected := func(pl *listPanelState) (PCSessionRow, bool) {
		return s.pcRowFor(s.pcInfo(), pl)
	}
	return []listPanelAction{
		{Label: func(*listPanelState) string { return s.trUI("New session") }, OnClick: func(*listPanelState) { s.openPCForm(reopen) }},
		{Label: func(*listPanelState) string { return s.trUI("Invite QR") }, OnClick: func(pl *listPanelState) {
			if row, ok := selected(pl); ok {
				s.pcShowInvite(row)
			}
		}},
		{Label: func(*listPanelState) string { return s.trUI("Renew") }, OnClick: func(pl *listPanelState) {
			if row, ok := selected(pl); ok {
				s.pcRun(pcOpRenew, row, reopen)
			}
		}},
		{Label: func(*listPanelState) string { return s.trUI("Close session") }, OnClick: func(pl *listPanelState) {
			if row, ok := selected(pl); ok {
				s.pcConfirmClose(row, reopen)
			}
		}},
	}
}

func pcRequest(op string, row PCSessionRow) PCRequest {
	return PCRequest{Op: op, SessionID: row.SessionID, Label: strings.TrimSpace(row.Label), Group: row.GroupMode}
}

// pcProgressKey / pcFailKey name an operation in the status line and the
// failure toast.
func pcProgressKey(op string) string {
	switch op {
	case pcOpCreate:
		return "Creating session\u2026"
	case pcOpRenew:
		return "Renewing session\u2026"
	case pcOpClose:
		return "Closing session\u2026"
	case pcOpBind:
		return "Binding session\u2026"
	case pcOpUnbind:
		return "Unbinding session\u2026"
	}
	return "Generating QR..."
}

func pcFailKey(op string) string {
	switch op {
	case pcOpCreate:
		return "Create failed"
	case pcOpRenew:
		return "Renew failed"
	case pcOpClose:
		return "Close failed"
	case pcOpBind:
		return "Bind failed"
	case pcOpUnbind:
		return "Unbind failed"
	}
	return "Invite failed"
}

// pcUnbindWarningKey is the warning toast for a close whose session did close
// but whose workspace unbind failed (A10 d4): the success path stands and this
// names the leftover; the detail is the done error through pcSafeError.
const pcUnbindWarningKey = "Closed, but the workspace was not unbound: %s"

// pcPrepare is the UI-goroutine half of an operation: the busy guard, then
// the host's prepare (resolve adapter / session, in-memory validation). The
// host hands back the blocking half for the goroutine, or a refusal.
func (s *Shell) pcPrepare(op string, row PCSessionRow) (func() (PCResult, error), error) {
	if s.opts.OnPCAction == nil {
		return nil, &PCRefusal{Reason: "PrivateClaw is unavailable in this session"}
	}
	if s.pcBusy {
		return nil, &PCRefusal{Reason: "PrivateClaw operation already in progress"}
	}
	run, err := s.opts.OnPCAction(op, pcRequest(op, row))
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, &PCRefusal{Reason: "PrivateClaw is unavailable in this session"}
	}
	return run, nil
}

// pcRun prepares on the UI goroutine and dispatches the blocking half.
func (s *Shell) pcRun(op string, row PCSessionRow, reopen func(string)) {
	run, err := s.pcPrepare(op, row)
	if err != nil {
		s.pcFail(op, row.SessionID, err)
		reopen(row.SessionID)
		return
	}
	s.pcDispatch(op, pcRequest(op, row), run, reopen)
}

// pcDispatch runs the host's blocking closure off the UI thread (relay dial /
// request / binding-store write) and finishes on it. The list keeps polling
// meanwhile; the busy flag is what protects against a second operation while
// CloseSession - which cannot be cancelled - is parked on a dead relay.
func (s *Shell) pcDispatch(op string, req PCRequest, run func() (PCResult, error), reopen func(string)) {
	s.pcBusy = true
	s.SetStatus(s.trUI(pcProgressKey(op)) + " \u00b7 " + s.pcName(req.Label, req.SessionID))
	safego.Go("tui2-pc-"+op, func() {
		res, err := run()
		s.ui(func() {
			s.pcBusy = false
			s.pcDone(req, res, err, reopen)
		})
	})
}

// pcDone lands on the UI goroutine with the result, on success AND on error:
// the host's done half unbinds the workspace after a close even when the relay
// call failed (the user asked to close the session; the legacy panel left the
// binding dangling).
func (s *Shell) pcDone(req PCRequest, res PCResult, err error, reopen func(string)) {
	op := req.Op
	// unbindErr is a close whose session did close but whose workspace unbind
	// failed. The success path stands and the error becomes a warning toast
	// beside the success toast - not "Close failed" for a session the relay
	// closed (A10 d4). Any other op keeps the done error as its result, and
	// the host's own callers still see it from the done half.
	var unbindErr error
	if s.opts.OnPCDone != nil {
		if doneErr := s.opts.OnPCDone(op, req, res, err); doneErr != nil {
			switch {
			case err != nil:
				debug.Log("tui2-pc", "%s: done half failed after the operation failed: %v", op, doneErr)
			case op == pcOpClose:
				unbindErr = doneErr
			default:
				err = doneErr
			}
		}
	}
	id := res.SessionID
	if id == "" {
		id = req.SessionID
	}
	if err != nil {
		s.pcFail(op, id, err)
		reopen(id)
		return
	}
	// Each success toast is projected to the mobile share with the same text
	// (D4, like /connect's), so the phone sharing the session learns what the
	// terminal user saw. Failures, refusals and the unbind warning carry host
	// error text and stay on the terminal (A10 d5).
	switch op {
	case pcOpCreate:
		msg := fmt.Sprintf(s.trUI("Session %s created"), s.pcName(req.Label, id))
		s.toast(msg, s.theme.Success)
		s.ProjectSystemLine(msg)
		s.SetStatus(msg)
		reopen(id)
		// The invite arrives with the created session: it goes straight into
		// the QR dialog, the one place it is visible.
		s.pcOpenInviteQR(res.InviteURI, id)
		return
	case pcOpRenew:
		msg := fmt.Sprintf(s.trUI("Session %s renewed"), s.pcName(req.Label, id))
		s.toast(msg, s.theme.Success)
		s.ProjectSystemLine(msg)
	case pcOpClose:
		msg := fmt.Sprintf(s.trUI("Session %s closed"), s.pcName(req.Label, id))
		s.toast(msg, s.theme.Success)
		s.ProjectSystemLine(msg)
		id = ""
		if unbindErr != nil {
			s.toast(fmt.Sprintf(s.trUI(pcUnbindWarningKey), s.pcUnbindDetail(unbindErr)), s.theme.Warning)
		}
	case pcOpBind:
		msg := fmt.Sprintf(s.trUI("Bound to session %s"), pcShortID(id))
		s.toast(msg, s.theme.Success)
		s.ProjectSystemLine(msg)
	case pcOpUnbind:
		msg := s.trUI("Unbound")
		s.toast(msg, s.theme.Success)
		s.ProjectSystemLine(msg)
	}
	s.SetStatus(s.trUI("PrivateClaw sessions"))
	reopen(id)
}

// pcFail reports an operation failure: a refusal (the host's reasoned no) as
// written with a warning colour, a client / relay error as "<op> failed: …"
// through pcSafeError in danger. A bind failure is the host's own sentence -
// a binding-store write or an adapter start, never a relay's - and is shown as
// written (F1 NB3): the host folds a failed rollback into it so the user
// learns the adapter may still be bound, and the friendly mapping would reduce
// that to "Request failed. Please retry shortly".
func (s *Shell) pcFail(op string, id string, err error) {
	var refusal *PCRefusal
	if errors.As(err, &refusal) && refusal != nil {
		msg := s.pcSafeError(op, err)
		s.toast(msg, s.theme.Warning)
		s.SetStatus(msg)
		return
	}
	detail := s.pcSafeError(op, err)
	if op == pcOpBind {
		detail = s.pcUnbindDetail(err)
	}
	msg := s.trUI(pcFailKey(op)) + ": " + detail
	s.toast(msg, s.theme.Danger)
	s.SetStatus(s.trUI(pcFailKey(op)) + " \u00b7 " + pcShortID(id))
}

// pcShowInvite is q on a row: the host resolves the invite URI in memory on
// the UI goroutine (GetInviteURI), the QR itself renders off it.
func (s *Shell) pcShowInvite(row PCSessionRow) {
	if s.opts.OnPCInvite == nil {
		s.toast(s.trUI("PrivateClaw is unavailable in this session"), s.theme.Warning)
		return
	}
	uri, err := s.opts.OnPCInvite(row.SessionID)
	if err != nil {
		s.pcFail(pcOpInvite, row.SessionID, err)
		return
	}
	s.pcOpenInviteQR(uri, row.SessionID)
}

// pcOpenInviteQR renders the QR off the UI goroutine (CPU) and opens the QR
// dialog on it. The dialog's URI line is the deliberate one place the invite
// is visible - that is how the phone gets it; c copies it, esc closes.
func (s *Shell) pcOpenInviteQR(uri, id string) {
	if strings.TrimSpace(uri) == "" {
		return
	}
	title := s.trUI("PrivateClaw invite") + " \u00b7 " + pcShortID(id)
	s.SetStatus(s.trUI("Generating QR...") + " \u00b7 " + pcShortID(id))
	safego.Go("tui2-pc-qr", func() {
		qr, err := qrcode.RenderCompact(uri)
		s.ui(func() {
			if err != nil {
				s.pcFail(pcOpInvite, id, err)
				return
			}
			if s.OpenQRDialog(title, uri, qr, s.trUI("Scan on the phone \u00b7 c copies the link")) {
				s.SetStatus(title)
			}
		})
	})
}

// pcConfirmClose asks before closing a session; the host callback runs only
// on the confirm button.
func (s *Shell) pcConfirmClose(row PCSessionRow, reopen func(string)) {
	if s.pcConfirm != nil || s.pcBusyRefusal() {
		return
	}
	title := s.trUI("Close session")
	body := fmt.Sprintf(s.trUI("Close session \u201c%s\u201d?"), s.pcRowTitle(row)) + "\n" +
		s.trUI("Participants lose access; the invite link stops working. This cannot be undone.")
	s.openIMConfirmDialog(&s.pcConfirm, imConfirmDialog{
		ID: "pc.close", Title: title, Width: 72, Body: body,
		ConfirmLabel: title, ConfirmColor: s.theme.Danger,
		OnConfirm: func() { s.pcRun(pcOpClose, row, reopen) },
	})
}

// pcConfirmUnbind asks before unbinding a bound session (enter on it).
func (s *Shell) pcConfirmUnbind(row PCSessionRow, reopen func(string)) {
	if s.pcConfirm != nil || s.pcBusyRefusal() {
		return
	}
	body := fmt.Sprintf(s.trUI("Unbind session \u201c%s\u201d?"), s.pcRowTitle(row)) + "\n" +
		s.trUI("Messages from this relay session no longer reach this workspace. The session itself stays open.")
	s.openIMConfirmDialog(&s.pcConfirm, imConfirmDialog{
		ID: "pc.unbind", Title: s.trUI("Unbind session"), Width: 72, Body: body,
		ConfirmLabel: s.trUI("Unbind"), ConfirmColor: s.theme.Danger,
		OnConfirm: func() { s.pcRun(pcOpUnbind, row, reopen) },
	})
}
