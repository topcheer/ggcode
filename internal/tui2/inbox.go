package tui2

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/subagent"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// Unified inbox (tui2-retirement U2). Every "something waits for you" event
// of the TUI - a permission approval, an ask_user questionnaire, a peer
// agent's DM awaiting this seat's approval, an unread LAN human message, a
// cron result that needs attention, a finished sub-agent, a worker report in
// the leader inbox - lands in ONE store. The legacy TUI (and tui2 before
// this) spread these over separate surfaces that were easy to miss; the
// status bar badge now counts unread items with the top-priority kind and
// /inbox lists them by priority.
//
// Rules (docs/guide/inbox.md):
//   - Producers register through inboxAddNow / inboxResolveNow only (no
//     polling): an item is RESOLVED only by its producer - the approval
//     answered, the question answered, the LAN DM replied to, the cron result
//     or the report viewed.
//   - Items dedupe by id: re-adding a pending item is a no-op.
//   - The store is mutex-protected so a producer on any goroutine may add
//     (the LAN hub callbacks, the notify path); the shell glue runs the
//     badge / hook / panel updates on the UI thread like the other stores.

// inboxAwayAfter is how long without a local keypress makes the user "away"
// for the cron_result rule: a one-shot that finishes while away is worth an
// item, a recurring success never is.
const inboxAwayAfter = 5 * time.Minute

// InboxKind is the kind of a pending item; the numeric order is the priority
// (lower first): approval > ask_user > lan_dm_approval > lan_dm > cron_result
// > subagent_done > leader_report.
type InboxKind int

const (
	InboxApproval InboxKind = iota
	InboxAskUser
	InboxLANDMApproval
	InboxLANDM
	InboxCronResult
	InboxSubagentDone
	InboxLeaderReport
)

var inboxKindNames = [...]string{
	"approval", "ask_user", "lan_dm_approval", "lan_dm", "cron_result", "subagent_done", "leader_report",
}

// String is the kind's stable name (tests, the panel, the notification
// mapping); i18n goes through trUI on this name.
func (k InboxKind) String() string {
	if k >= 0 && int(k) < len(inboxKindNames) {
		return inboxKindNames[k]
	}
	return "unknown"
}

// InboxItem is one pending thing.
type InboxItem struct {
	// ID is the producer's stable id ("approval:<id>", "lan_dm:<node>:<n>",
	// "cron:<job>:<turn>", ...); it is the dedupe and resolve key.
	ID     string
	Kind   InboxKind
	Title  string
	Detail string
	At     time.Time
	Read   bool
	// Open navigates to the item's surface on the UI thread (the dialog, the
	// panel, the transcript row); nil when the item has no surface of its
	// own (the approval and questionnaire modals already have the floor).
	Open func()
}

// inboxStore is the priority-sorted pending set. Safe for concurrent use;
// the shell keeps the UI-thread confinement for everything derived from it
// (badge, panel, hooks).
type inboxStore struct {
	mu    sync.Mutex
	items map[string]InboxItem
	// order is the insertion order of pending ids (stable within a kind).
	order []string
	// rev counts every change; the panel polls it to refresh live.
	rev uint64
}

func newInboxStore() *inboxStore {
	return &inboxStore{items: map[string]InboxItem{}}
}

// Add inserts a new pending item. An item with the same id that is still
// pending is left alone (dedupe) and Add returns false.
func (in *inboxStore) Add(item InboxItem) bool {
	if in == nil || strings.TrimSpace(item.ID) == "" {
		return false
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.items == nil {
		in.items = map[string]InboxItem{}
	}
	if _, exists := in.items[item.ID]; exists {
		return false
	}
	in.items[item.ID] = item
	in.order = append(in.order, item.ID)
	in.rev++
	return true
}

// Resolve removes a pending item (its producer decided it).
func (in *inboxStore) Resolve(id string) (InboxItem, bool) {
	if in == nil {
		return InboxItem{}, false
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	item, ok := in.items[id]
	if !ok {
		return InboxItem{}, false
	}
	delete(in.items, id)
	in.removeOrder(id)
	in.rev++
	return item, true
}

// ResolveKind resolves every pending item of a kind, or only those match
// accepts (nil match = all of the kind). It returns the resolved items.
// match is producer code and never runs under the store's lock: the kind's
// items are snapshotted first, matched outside, then removed.
func (in *inboxStore) ResolveKind(kind InboxKind, match func(InboxItem) bool) []InboxItem {
	if in == nil {
		return nil
	}
	candidates := in.itemsOfKind(kind)
	matched := make([]InboxItem, 0, len(candidates))
	for _, item := range candidates {
		if match == nil || match(item) {
			matched = append(matched, item)
		}
	}
	return in.removeAll(matched)
}

// itemsOfKind snapshots the pending items of a kind in insertion order.
func (in *inboxStore) itemsOfKind(kind InboxKind) []InboxItem {
	in.mu.Lock()
	defer in.mu.Unlock()
	var out []InboxItem
	for _, id := range in.order {
		if item, ok := in.items[id]; ok && item.Kind == kind {
			out = append(out, item)
		}
	}
	return out
}

// removeAll removes the listed items that are still pending and returns
// exactly those, sorted by priority (kind) and, within a kind, in the order
// they were added: the store's insertion order is a monotonic sequence, so
// the result depends neither on the clock resolution nor on ids sorting as
// text ("...:10:0" before "...:9:0"). An item its producer resolved in the
// meantime (while a ResolveKind match ran outside the lock) is skipped: that
// resolution already fired its own event.
func (in *inboxStore) removeAll(items []InboxItem) []InboxItem {
	if len(items) == 0 {
		return nil
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	wanted := make(map[string]bool, len(items))
	for _, item := range items {
		if _, still := in.items[item.ID]; still {
			wanted[item.ID] = true
		}
	}
	var resolved []InboxItem
	for _, id := range in.order {
		if wanted[id] {
			resolved = append(resolved, in.items[id])
		}
	}
	if len(resolved) == 0 {
		return nil
	}
	for _, item := range resolved {
		delete(in.items, item.ID)
		in.removeOrder(item.ID)
	}
	in.rev++
	if len(resolved) > 1 {
		resolved = sortInboxItemsByKind(resolved)
	}
	return resolved
}

// sortInboxItemsByKind orders by priority (kind) alone and keeps the input
// order within a kind (a stable insertion sort, like sortInboxItems; the
// input is already in insertion order, which is what must survive).
func sortInboxItemsByKind(items []InboxItem) []InboxItem {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j].Kind < items[j-1].Kind; j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
	return items
}

// MarkRead sets the read flag of a pending item.
func (in *inboxStore) MarkRead(id string, read bool) bool {
	if in == nil {
		return false
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	item, ok := in.items[id]
	if !ok || item.Read == read {
		return false
	}
	item.Read = read
	in.items[id] = item
	in.rev++
	return true
}

func (in *inboxStore) removeOrder(id string) {
	for i, x := range in.order {
		if x == id {
			in.order = append(in.order[:i], in.order[i+1:]...)
			return
		}
	}
}

// Get returns a pending item by id.
func (in *inboxStore) Get(id string) (InboxItem, bool) {
	if in == nil {
		return InboxItem{}, false
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	item, ok := in.items[id]
	return item, ok
}

// List returns the pending items sorted by priority (kind) then time
// (oldest first within a kind, like a queue).
func (in *inboxStore) List() []InboxItem {
	if in == nil {
		return nil
	}
	in.mu.Lock()
	out := make([]InboxItem, 0, len(in.items))
	for _, id := range in.order {
		if item, ok := in.items[id]; ok {
			out = append(out, item)
		}
	}
	in.mu.Unlock()
	return sortInboxItems(out)
}

// Unread counts the unread items and names the top-priority kind among them.
func (in *inboxStore) Unread() (n int, top InboxKind, ok bool) {
	for _, item := range in.List() {
		if item.Read {
			continue
		}
		if !ok {
			top, ok = item.Kind, true
		}
		n++
	}
	return n, top, ok
}

// Len is the number of pending items.
func (in *inboxStore) Len() int {
	if in == nil {
		return 0
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	return len(in.items)
}

// Revision changes on every add / resolve / mark; the panel compares it.
func (in *inboxStore) Revision() uint64 {
	if in == nil {
		return 0
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.rev
}

func sortInboxItems(items []InboxItem) []InboxItem {
	// Insertion sort: the inbox holds a handful of items and this keeps the
	// sort stable without the sort package's reflect-based swaps.
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && inboxLess(items[j], items[j-1]); j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
	return items
}

func inboxLess(a, b InboxItem) bool {
	if a.Kind != b.Kind {
		return a.Kind < b.Kind
	}
	if !a.At.Equal(b.At) {
		return a.At.Before(b.At)
	}
	return a.ID < b.ID
}

// ---- shell glue (UI thread) ----

// inboxAddNow lands a pending item. Must run on the UI thread; producers on
// other goroutines wrap it in s.ui (the LAN hub callbacks already do).
func (s *Shell) inboxAddNow(item InboxItem) {
	if s == nil || s.inbox == nil || strings.TrimSpace(item.ID) == "" {
		return
	}
	if item.At.IsZero() {
		item.At = time.Now()
	}
	if !s.inbox.Add(item) {
		return
	}
	s.inboxChanged()
	if s.opts.OnInboxAdded != nil {
		s.opts.OnInboxAdded(item)
	}
}

// inboxResolveNow resolves a pending item (its producer decided it).
func (s *Shell) inboxResolveNow(id string) {
	if s == nil || s.inbox == nil {
		return
	}
	item, ok := s.inbox.Resolve(id)
	if !ok {
		return
	}
	s.inboxChanged()
	if s.opts.OnInboxResolved != nil {
		s.opts.OnInboxResolved(item)
	}
}

// inboxResolveKindNow resolves every item of a kind (match narrows it).
func (s *Shell) inboxResolveKindNow(kind InboxKind, match func(InboxItem) bool) {
	if s == nil || s.inbox == nil {
		return
	}
	resolved := s.inbox.ResolveKind(kind, match)
	if len(resolved) == 0 {
		return
	}
	s.inboxChanged()
	if s.opts.OnInboxResolved != nil {
		for _, item := range resolved {
			s.opts.OnInboxResolved(item)
		}
	}
}

// inboxMarkReadNow flips an item's read flag; the badge follows.
func (s *Shell) inboxMarkReadNow(id string, read bool) {
	if s == nil || s.inbox == nil {
		return
	}
	if s.inbox.MarkRead(id, read) {
		s.inboxChanged()
	}
}

// inboxChanged refreshes what derives from the store: the header badge and
// an open inbox panel.
func (s *Shell) inboxChanged() {
	s.updateHeaderHint()
	if p := s.inboxPanel; p != nil {
		p.refreshLive()
	}
}

// inboxBadge is the header-hint suffix: the unread count with the
// top-priority kind and the way in (" · 3 pending (approval) · /inbox").
func (s *Shell) inboxBadge() string {
	if s == nil || s.inbox == nil {
		return ""
	}
	n, top, ok := s.inbox.Unread()
	if !ok || n == 0 {
		return ""
	}
	return fmt.Sprintf(s.trUI(" · %d pending (%s) · /inbox"), n, s.trUI(top.String()))
}

// The inbox's unread count is a dashboard row of the right sidebar ("Inbox 2
// pending (approval)", opening /inbox) since the status bar badge left it -
// owner report 2027-01-02: the badge, the fleet summary and the agents strip
// squeezed the context meter out of the bar. The sidebar hides itself below
// responsiveSidebarMinWidth, so the row needs no width rule of its own.
//
// updateInboxBadge refreshes that row: its presence and text depend only on
// the inbox, never on the activity status, so nothing flickers while statuses
// change.
func (s *Shell) updateInboxBadge() {
	if s == nil || s.inbox == nil {
		return
	}
	s.refreshSidebarDashboard()
	s.refreshSidebarRoom()
}

// inboxBadgeTextValue is the inbox's sidebar row text ("" without unread
// items): the unread count with the top-priority kind, the former status bar
// badge's wording.
func (s *Shell) inboxBadgeTextValue() string {
	if s == nil || s.inbox == nil {
		return ""
	}
	n, top, ok := s.inbox.Unread()
	if !ok || n == 0 {
		return ""
	}
	return s.trf("%d pending (%s)", n, s.trUI(top.String()))
}

// inboxUnreadOfKind counts the unread items of one kind (the Room block's
// "Cron N due" line, sidebar_room.go).
func (s *Shell) inboxUnreadOfKind(kind InboxKind) int {
	if s == nil || s.inbox == nil {
		return 0
	}
	n := 0
	for _, item := range s.inbox.List() {
		if item.Kind == kind && !item.Read {
			n++
		}
	}
	return n
}

// InboxItems returns the pending items in priority order (a copy). UI-thread
// confined like the rest of the shell: callers off the thread go through
// Post.
func (s *Shell) InboxItems() []InboxItem {
	if s == nil || s.inbox == nil {
		return nil
	}
	return s.inbox.List()
}

// noteActivity records a local keypress; "away" for the cron_result rule is
// no activity for inboxAwayAfter.
func (s *Shell) noteActivity() {
	s.lastActivityAt = time.Now()
}

// userAway reports whether the user has not touched the TUI for a while.
func (s *Shell) userAway() bool {
	if s.lastActivityAt.IsZero() {
		return false
	}
	return time.Since(s.lastActivityAt) > s.awayAfter()
}

// awayAfter is the inactivity threshold: the Options override when set
// (embedding and tests), the 5-minute default otherwise.
func (s *Shell) awayAfter() time.Duration {
	if s != nil && s.opts.InboxAwayAfter > 0 {
		return s.opts.InboxAwayAfter
	}
	return inboxAwayAfter
}

// ---- cron_result producer ----

// CronTurnInfo names the scheduled job a cron-fired turn belongs to.
type CronTurnInfo struct {
	JobID   string
	OneShot bool
	// Origin labels what fired the turn: "" and "cron" are the session
	// scheduler's jobs (the historical behaviour); CronOriginIntention a fired
	// intention, whose transcript rows and inbox labels name the intention
	// instead of a cron job.
	Origin string
}

// CronOriginIntention is CronTurnInfo.Origin for a turn the intentions engine
// fired. Its JobID then reads "intention <id>" (the engine's prompt prefix).
const CronOriginIntention = "intention"

// IsIntention reports whether the turn was fired by the intentions engine.
func (i CronTurnInfo) IsIntention() bool { return i.Origin == CronOriginIntention }

// tag is the source the transcript's literal system rows name for the turn:
// "[cron] firing" or "[intention] firing".
func (i CronTurnInfo) tag() string {
	if i.IsIntention() {
		return CronOriginIntention
	}
	return "cron"
}

// subject is the inbox item's subject: the cron job id, or the intention id
// without the "intention " prefix the JobID carries; "?" when unknown.
func (i CronTurnInfo) subject() string {
	job := i.JobID
	if i.IsIntention() {
		job = strings.TrimPrefix(job, "intention ")
	}
	if job == "" {
		return "?"
	}
	return job
}

// finishedKey and failedKey are the trUI keys of the inbox item the turn
// files when it fails (or a one-shot finishes while the user is away).
func (i CronTurnInfo) finishedKey() string {
	if i.IsIntention() {
		return "Intention %s finished"
	}
	return "Cron job %s finished"
}

func (i CronTurnInfo) failedKey() string {
	if i.IsIntention() {
		return "Intention %s failed"
	}
	return "Cron job %s failed"
}

// cronTurnInfoForPrompt resolves the job a prompt-only SubmitCron belongs to
// (the scheduler's runtime wiring passes the id; this is the fallback). An
// unknown prompt is treated as a recurring job: only a failure is inbox-worthy.
func (s *Shell) cronTurnInfoForPrompt(text string) CronTurnInfo {
	if s == nil || s.opts.CronProvider == nil {
		return CronTurnInfo{}
	}
	var best CronTurnInfo
	var lastFire time.Time
	for _, j := range s.opts.CronProvider() {
		if j.Prompt != text {
			continue
		}
		if best.JobID == "" || j.LastFire.After(lastFire) {
			best = CronTurnInfo{JobID: j.ID, OneShot: !j.Recurring}
			lastFire = j.LastFire
		}
	}
	return best
}

// fileCronResult runs at turn end for a cron-fired turn (or an intention-fired
// one, labelled as such): a failed run is always an inbox item, a one-shot that
// finished while the user was away is one too, and a recurring success (the
// user is watching, or the job will fire again) never is.
func (s *Shell) fileCronResult(turn int, failed, canceled bool, err error) {
	info, ok := s.cronTurns[turn]
	if !ok {
		return
	}
	delete(s.cronTurns, turn)
	if canceled || (!failed && !(info.OneShot && s.userAway())) {
		return
	}
	job := info.subject()
	item := InboxItem{
		ID:    fmt.Sprintf("cron:%s:%d", job, turn),
		Kind:  InboxCronResult,
		Open:  func() { s.OpenCron() },
		Title: fmt.Sprintf(s.trUI(info.finishedKey()), job),
	}
	if failed {
		item.Title = fmt.Sprintf(s.trUI(info.failedKey()), job)
		item.Detail = compactOneLine(s.userFacingError(err), 200)
	} else {
		item.Detail = s.trUI("The one-shot run finished while you were away.")
	}
	s.inboxAddNow(item)
}

// ---- subagent_done / leader_report producers ----

// fileSubagentDoneItems files one item per drained idle report (the digest
// turn that delivers them still runs); entry is the transcript row of that
// digest, the item's "open" target.
func (s *Shell) fileSubagentDoneItems(reports []subagent.IdleReport, entry int) {
	for _, r := range reports {
		r := r
		name := strings.TrimSpace(r.Name)
		if name == "" {
			name = r.ID
		}
		s.inboxAddNow(InboxItem{
			ID:     "subagent:" + r.ID,
			Kind:   InboxSubagentDone,
			Title:  fmt.Sprintf(s.trUI("%s finished (%s)"), name, string(r.Status)),
			Detail: compactOneLine(firstNonEmpty(r.Summary, r.Result), 200),
			Open:   func() { s.jumpToEntry(entry) },
		})
	}
}

// fileLeaderReportItems files one item per drained worker report; entry is
// the transcript row of the digest turn that consumed them.
func (s *Shell) fileLeaderReportItems(sessionID string, msgs []toolpkg.InboxMessage, entry int) {
	for i, m := range msgs {
		m := m
		from := strings.TrimSpace(m.From)
		if from == "" {
			from = "worker"
		}
		kind := strings.TrimSpace(m.Kind)
		if kind == "" {
			kind = "worker"
		}
		s.inboxAddNow(InboxItem{
			ID:     fmt.Sprintf("leader:%s:%d:%d", sessionID, m.Seq, i),
			Kind:   InboxLeaderReport,
			Title:  fmt.Sprintf(s.trUI("%s (%s)"), from, kind),
			Detail: compactOneLine(firstNonEmpty(m.Summary, m.Content), 200),
			Open:   func() { s.jumpToEntry(entry) },
		})
	}
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// resolveReportItemsNow resolves the transcript-bound kinds (subagent_done,
// leader_report). Their Open target is a row of the transcript they were
// filed against, so they cannot outlive that transcript: SetMessages runs
// this when a session switch, a new session or a branch replaces it. The
// other kinds (a pending approval, a question, a LAN DM) are not the old
// transcript's and survive the switch as they are.
func (s *Shell) resolveReportItemsNow() {
	s.inboxResolveKindNow(InboxSubagentDone, nil)
	s.inboxResolveKindNow(InboxLeaderReport, nil)
}

// askUserFirstPrompt is the questionnaire item's one-line detail.
func askUserFirstPrompt(req toolpkg.AskUserRequest) string {
	if len(req.Questions) == 0 {
		return ""
	}
	return compactOneLine(firstNonEmpty(req.Questions[0].Prompt, req.Questions[0].Title), 200)
}
