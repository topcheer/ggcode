package peers

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/session"
)

// Human is the From name of the human member of the Room.
const Human = "human"

// MessageKind tells the Room view how to render a message.
type MessageKind string

const (
	KindPost        MessageKind = "post"
	KindAssignment  MessageKind = "assignment"
	KindDeclination MessageKind = "declination"
	KindJoin        MessageKind = "join"
	KindLeave       MessageKind = "leave"
	KindNotice      MessageKind = "notice"
)

// Message is one line of the Room log.
type Message struct {
	ID        int64       `json:"id"`
	At        time.Time   `json:"at"`
	From      string      `json:"from"`
	Kind      MessageKind `json:"kind"`
	Text      string      `json:"text"`
	Mentions  []string    `json:"mentions,omitempty"`
	InReplyTo int64       `json:"in_reply_to,omitempty"`
	Task      string      `json:"task,omitempty"`
	Urgent    bool        `json:"urgent,omitempty"`
	// Card is the structured part of a post addressed to the human (a
	// seat's room_say with `card`, card.go); nil on every other message. A
	// node that does not know the field ignores it.
	Card *RoomCard `json:"card,omitempty"`
	// CardResolved is set in memory - by ResolveCard and by the replay of its
	// log mark - on a card post whose author closed it (room_say with
	// close_card): the human's inbox drops it like an answered card. It never
	// rides the message's own line (the mark is its own line, see ResolveCard)
	// nor any wire form.
	CardResolved bool `json:"-"`
	// Images are the image attachments of a post, as paths under the Room's
	// attachments directory (image.SaveAttachment): a pasted image in the Room
	// composer, an IM photo bridged into the Room. Every seat the post wakes
	// reads them as image input on that turn (ImageRunner); every reader - the
	// Room view, the digest, IM - shows one ImageMarker per attachment next to
	// the text (MarkerText). The text may be empty when images ride along. A
	// node that does not know the field ignores it; the paths are local, so a
	// remote reader sees the markers only.
	Images []string `json:"images,omitempty"`
}

// Subscription is which Room messages wake an agent.
type Subscription string

const (
	SubMentions Subscription = "mentions"
	SubAll      Subscription = "all"
	SubNone     Subscription = "none"
)

// A mention is an @name at a word boundary: the character before @ must not be
// a word character, so mail@example.com is not a mention of "example".
var mentionRE = regexp.MustCompile(`(?:^|[^A-Za-z0-9_.-])@([A-Za-z0-9_-]+)`)

// AllMention is the token that addresses every agent.
const AllMention = "all"

// ParseMentions returns the @names in text (without the @), in order, deduplicated.
func ParseMentions(text string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range mentionRE.FindAllStringSubmatch(text, -1) {
		n := m[1]
		if seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	return out
}

// RoomDir returns the directory holding the Room state of a host workspace:
// ~/.ggcode/rooms/<key>/ where key is derived from the normalized path - the
// same convention the session store uses for its workspace field.
func RoomDir(hostWorkspace string) (string, error) {
	return RoomDirIn(config.HomeDir(), hostWorkspace)
}

// RoomDirIn is RoomDir with an explicit ggcode home (the directory that holds
// .ggcode).
func RoomDirIn(ggcodeHome, hostWorkspace string) (string, error) {
	norm := session.NormalizeWorkspacePath(hostWorkspace)
	if norm == "" {
		return "", errors.New("peers: empty host workspace")
	}
	sum := sha256.Sum256([]byte(norm))
	key := hex.EncodeToString(sum[:])[:16]
	dir := filepath.Join(ggcodeHome, ".ggcode", "rooms", key)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("peers: creating room dir %s: %w", dir, err)
	}
	return dir, nil
}

// Room is the shared discussion stream of the process: an append-only log
// every member (the human and every agent) reads, with per-agent read cursors
// and subscriptions. It has no intelligence; wake decisions are made by Fleet.
type Room struct {
	mu     sync.Mutex
	path   string // "" for an in-memory room
	f      *os.File
	msgs   []Message
	nextID int64
	// gen is the Room's generation: 0 until the first Reset, then one more
	// per Reset (a client clears what it shows when it changes). Persisted
	// through the reset tombstone (see Reset / replay).
	gen      int64
	lastRead map[string]int64
	subs     map[string]Subscription
	OnPost   func(Message) // called (outside the lock) after every appended message
	// waiters are the pending Ask questions (reply.go), oldest first.
	waiters []*replyWaiter
	// OnLateReply is called (outside the lock) with the asker of a reply whose
	// question nobody waits for any more (see Ask): the Fleet posts a notice
	// to the asker. Optional; install it with SetOnLateReply.
	OnLateReply func(asker string, reply Message)
	// lanChained marks that the LAN relay hooked OnPost (lan.go); written
	// under r.mu.
	lanChained bool
	// ResolveSeat maps a @mention token to the roster member it addresses
	// beyond the plain name match - the fleet's seat ids (seat_id.go): a seat's
	// LAN id names it like its roster name. The fleet's is lock-free, so the
	// Room calls it under its own lock. nil keeps the plain match.
	ResolveSeat func(mention string) (string, bool)
	// SeatID renders a member's name the way humans and models read it (the
	// digest's speaker labels); nil keeps the names as they are.
	SeatID func(name string) string
}

// OpenRoom opens the Room of a host workspace (creating the log if needed)
// and replays it.
func OpenRoom(hostWorkspace string) (*Room, error) {
	dir, err := RoomDir(hostWorkspace)
	if err != nil {
		return nil, err
	}
	return OpenRoomAt(filepath.Join(dir, "room.jsonl"))
}

// OpenRoomAt opens (and replays) a Room log at path; an empty path gives an
// in-memory Room.
func OpenRoomAt(path string) (*Room, error) {
	r := &Room{path: path, nextID: 1, lastRead: map[string]int64{}, subs: map[string]Subscription{}}
	if path == "" {
		return r, nil
	}
	if err := r.replay(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("peers: opening room log %s: %w", path, err)
	}
	r.f = f
	return r, nil
}

// Close releases the log file.
func (r *Room) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f != nil {
		err := r.f.Close()
		r.f = nil
		return err
	}
	return nil
}

// Reset empties the Room and deletes its log (/room close): the file is
// removed and reopened with one reset tombstone; the replayed messages,
// read cursors, subscriptions and pending questions are dropped. An
// in-memory Room is just cleared. The hooks (OnPost, OnLateReply) stay
// installed.
//
// Message ids stay monotonic: a client's cursor ("room=37") keeps meaning
// "everything after 37" - across the reset and across a restart, because
// the tombstone ({"reset":37,"gen":1}) carries the id floor and the
// generation into the fresh file.
func (r *Room) Reset() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gen++
	if r.path != "" {
		if r.f != nil {
			_ = r.f.Close()
			r.f = nil
		}
		if err := os.Remove(r.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		f, err := os.OpenFile(r.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return fmt.Errorf("peers: opening room log %s: %w", r.path, err)
		}
		r.f = f
		if r.nextID > 1 {
			if _, err := fmt.Fprintf(f, "{\"reset\":%d,\"gen\":%d}\n", r.nextID-1, r.gen); err != nil {
				return fmt.Errorf("peers: writing the reset mark of %s: %w", r.path, err)
			}
		}
	}
	r.msgs = nil
	r.lastRead = map[string]int64{}
	r.subs = map[string]Subscription{}
	r.waiters = nil
	return nil
}

// Generation is the Room's generation (0 until the first Reset, then one
// more per Reset).
func (r *Room) Generation() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.gen
}

// IDFloor is the newest message id the Room ever handed out (0 before the
// first message). After a Reset it is the id the old log stopped at: every
// message of the new log gets a higher id.
func (r *Room) IDFloor() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.nextID - 1
}

func (r *Room) replay() error {
	f, err := os.Open(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("peers: reading room log %s: %w", r.path, err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var row struct {
			Message
			Reset *int64 `json:"reset"` // a reset tombstone (Room.Reset): the id floor
			Gen   int64  `json:"gen"`
			// CardResolved marks a card its author closed (ResolveCard): the
			// card's message id, not a message itself.
			CardResolved *int64 `json:"card_resolved"`
			By           string `json:"by"`
		}
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			// A corrupt line never stops the Room; it is skipped.
			continue
		}
		if row.CardResolved != nil {
			// The mark follows the card's own line, so the message is already
			// replayed; one that names nothing is a dangling mark (a hand-edited
			// log) and changes nothing.
			if !r.markCardResolvedLocked(*row.CardResolved) {
				debug.Log("peers", "room log %s: card_resolved %d names no message", r.path, *row.CardResolved)
			}
			continue
		}
		if row.Reset != nil {
			// Not a message: where the previous log stopped and which
			// generation the Room is in.
			if *row.Reset >= r.nextID {
				r.nextID = *row.Reset + 1
			}
			if row.Gen > r.gen {
				r.gen = row.Gen
			}
			continue
		}
		m := row.Message
		if m.ID >= r.nextID {
			r.nextID = m.ID + 1
		}
		r.msgs = append(r.msgs, m)
	}
	return sc.Err()
}

// Post appends a message from the given member, parsing @mentions, persisting
// it and notifying OnPost watchers.
func (r *Room) Post(from, text string, kind MessageKind) (Message, error) {
	m := Message{At: time.Now(), From: from, Kind: kind, Text: text, Mentions: ParseMentions(text)}
	return r.Append(m)
}

// PostImages is Post for a human post with image attachments by path (the
// Room composer's paste, an IM photo): the same post path - mentions wake
// agents - with Images set. The text may be empty when images ride along.
func (r *Room) PostImages(from, text string, images []string) (Message, error) {
	m := Message{At: time.Now(), From: from, Kind: KindPost, Text: text, Mentions: ParseMentions(text), Images: images}
	return r.Append(m)
}

// ReplyImages is PostReply with image attachments (the human's IM answer that
// carried a photo): in_reply_to threads it under the question like PostReply.
func (r *Room) ReplyImages(from, text string, images []string, inReplyTo int64) (Message, error) {
	if !r.hasMessage(inReplyTo) {
		return Message{}, fmt.Errorf("peers: no message %d to reply to", inReplyTo)
	}
	return r.Append(Message{From: from, Kind: KindPost, Text: text, Images: images, InReplyTo: inReplyTo})
}

// Append appends a fully formed message (used for join / leave / assignment
// rows that carry extra fields).
func (r *Room) Append(m Message) (Message, error) {
	return r.appendWith(func(int64) Message { return m })
}

// appendWith assigns the next id and lets build finalize the message with it
// (Ask embeds the id - the reply token - in the question text and registers
// its waiter in the same critical section, so no reply can slip between the
// post and the registration). After the unlock the message goes to the
// waiter it answers, then to OnPost, then - when it is a reply nobody waits
// for - to OnLateReply (reply.go).
func (r *Room) appendWith(build func(id int64) Message) (Message, error) {
	r.mu.Lock()
	m := build(r.nextID)
	if m.At.IsZero() {
		m.At = time.Now()
	}
	if m.Mentions == nil {
		m.Mentions = ParseMentions(m.Text)
	}
	m.ID = r.nextID
	r.nextID++
	if r.f != nil {
		b, err := json.Marshal(m)
		if err == nil {
			_, err = r.f.Write(append(b, '\n'))
		}
		if err != nil {
			r.mu.Unlock()
			return Message{}, fmt.Errorf("peers: writing room log: %w", err)
		}
	}
	r.msgs = append(r.msgs, m)
	w, asker := r.routeLocked(m)
	fn, lateFn := r.OnPost, r.OnLateReply
	r.mu.Unlock()
	if w != nil {
		select {
		case w.ch <- m:
		default:
		}
	}
	if fn != nil {
		fn(m)
	}
	if w == nil && asker != "" && lateFn != nil {
		lateFn(asker, m)
	}
	return m, nil
}

// Messages returns a copy of the whole log (oldest first).
func (r *Room) Messages() []Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Message, len(r.msgs))
	copy(out, r.msgs)
	return out
}

// cardResolvedMark is the log line ResolveCard writes in place of a message:
// {"card_resolved":<id>,"by":<agent>}. Like the reset tombstone it is not
// a message (no id, no OnPost, no wake) - closing a card posts nothing - and
// the replay turns it back into Message.CardResolved, so the closure survives
// a restart.
type cardResolvedMark struct {
	CardResolved int64  `json:"card_resolved"`
	By           string `json:"by"`
}

// ResolveCard closes the card posted as message id (room_say with
// close_card): nothing is posted, the mark goes to the log and the message
// carries CardResolved from here on, so every surface that reads the Room
// drops the card from the human's inbox. Only the card's author may: another
// member, an unknown id or a message without a card is refused with the reason
// the model can act on. Closing twice is not an error.
func (r *Room) ResolveCard(id int64, agent string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.messageLocked(id)
	switch {
	case m == nil:
		return fmt.Errorf("peers: no message %d", id)
	case m.Card == nil:
		return fmt.Errorf("peers: message %d carries no card", id)
	case m.From != agent:
		return fmt.Errorf("peers: card %d was posted by %s; only its author may close it", id, m.From)
	case m.CardResolved:
		return nil
	}
	err := r.writeCardResolvedMark(id, agent)
	if err == nil {
		m.CardResolved = true
	}
	return err
}

// messageLocked is the message with that id (a pointer into the log, valid
// under r.mu), nil when there is none.
func (r *Room) messageLocked(id int64) *Message {
	for i := len(r.msgs) - 1; i >= 0; i-- {
		if r.msgs[i].ID == id {
			return &r.msgs[i]
		}
	}
	return nil
}

// writeCardResolvedMark appends the card_resolved mark to the log (a Room
// without a file keeps the flag in memory only).
func (r *Room) writeCardResolvedMark(id int64, agent string) error {
	if r.f == nil {
		return nil
	}
	b, err := json.Marshal(cardResolvedMark{CardResolved: id, By: agent})
	if err == nil {
		_, err = r.f.Write(append(b, '\n'))
	}
	if err != nil {
		return fmt.Errorf("peers: writing room log: %w", err)
	}
	return nil
}

// markCardResolvedLocked sets CardResolved on the message with that id and
// reports whether it carries a card (the replay of a card_resolved mark). The
// author check is ResolveCard's at write time; the log is read back as it
// was written.
func (r *Room) markCardResolvedLocked(id int64) bool {
	if m := r.messageLocked(id); m != nil {
		m.CardResolved = true
		return m.Card != nil
	}
	return false
}

// Since returns the messages with ID > cursor (oldest first).
func (r *Room) Since(cursor int64) []Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Message
	for _, m := range r.msgs {
		if m.ID > cursor {
			out = append(out, m)
		}
	}
	return out
}

// Last returns the newest message id (0 when empty).
func (r *Room) Last() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.msgs) == 0 {
		return 0
	}
	return r.msgs[len(r.msgs)-1].ID
}

// MarkRead advances the member's cursor to the newest message and returns it.
func (r *Room) MarkRead(member string) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := int64(0)
	if len(r.msgs) > 0 {
		id = r.msgs[len(r.msgs)-1].ID
	}
	r.lastRead[member] = id
	return id
}

// Unread returns the messages after the member's cursor, capped to maxMsgs
// and maxBytes of text (newest kept, the member's mentions always kept and
// placed first). The returned cursor is the newest id; the caller marks it
// read when the agent has consumed the slice.
func (r *Room) Unread(member string, maxMsgs, maxBytes int) ([]Message, int64) {
	r.mu.Lock()
	cursor := r.lastRead[member]
	all := make([]Message, 0, len(r.msgs))
	for _, m := range r.msgs {
		if m.ID > cursor {
			all = append(all, m)
		}
	}
	newest := cursor
	if len(r.msgs) > 0 {
		newest = r.msgs[len(r.msgs)-1].ID
	}
	r.mu.Unlock()
	if len(all) == 0 {
		return nil, cursor
	}
	mentioned := func(m Message) bool { return r.addressed(m, member) }
	// Drop the oldest non-mentioned messages beyond maxMsgs.
	drop := make([]bool, len(all))
	for i := 0; i < len(all)-maxMsgs; i++ {
		if !mentioned(all[i]) {
			drop[i] = true
		}
	}
	// Byte cap: keep dropping the oldest non-mentioned until the text fits.
	total := 0
	for i, m := range all {
		if !drop[i] {
			total += len(m.Text)
		}
	}
	for i := 0; i < len(all) && total > maxBytes; i++ {
		if drop[i] || mentioned(all[i]) {
			continue
		}
		total -= len(all[i].Text)
		drop[i] = true
	}
	out := make([]Message, 0, len(all))
	for pass := 0; pass < 2; pass++ {
		for i, m := range all {
			if drop[i] || (pass == 0) != mentioned(m) {
				continue
			}
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return nil, cursor
	}
	return out, newest
}

// SetSubscription changes the member's wake rule.
func (r *Room) SetSubscription(member string, s Subscription) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.subs[member] = s
}

// Subscription returns the member's wake rule (mentions when never set).
func (r *Room) Subscription(member string) Subscription {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.subs[member]; ok {
		return s
	}
	return SubMentions
}

// Addressed reports whether msg mentions member (or everyone). Names are
// matched case-insensitively: a human typing @Dev means the agent "dev".
func Addressed(msg Message, member string) bool {
	return addressedBy(msg, member, nil)
}

// addressed is Addressed with the Room's seat resolver (ResolveSeat): a seat's
// id - its nick_role composite or its LAN agent nick - addresses it like its
// roster name.
func (r *Room) addressed(msg Message, member string) bool {
	return addressedBy(msg, member, r.ResolveSeat)
}

// ImageMarker is what every reader shows for an image attachment it does not
// open: one per attachment, after the text (MarkerText).
const ImageMarker = "[image]"

// MarkerText is the message as a member reads it without the images: the text
// followed by one ImageMarker per attachment - the digest, room_history, the
// Room view and the IM lines all render a post through this, so a seat that
// is not given the images still sees how many there are. A message without
// images is its text.
func (m Message) MarkerText() string {
	if len(m.Images) == 0 {
		return m.Text
	}
	var b strings.Builder
	b.WriteString(m.Text)
	for range m.Images {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(ImageMarker)
	}
	return b.String()
}

// FormatDigest renders unread messages as the text an agent receives when it
// is woken: the messages that address it first, then the rest, each with its
// speaker and kind. Speakers and mentions are roster names (a Room without
// seat ids).
func FormatDigest(member string, msgs []Message) string {
	return FormatDigestIDs(member, msgs, nil, nil)
}

// FormatDigestIDs is FormatDigest for a fleet with seat ids: resolve maps a
// @mention to the roster member it addresses (nil: the plain name match) and
// display renders a speaker the way humans and models read it (nil: as it
// is). The woken member is shown through display too.
func FormatDigestIDs(member string, msgs []Message, resolve func(string) (string, bool), display func(string) string) string {
	show := func(name string) string {
		if display != nil {
			return display(name)
		}
		return name
	}
	var b strings.Builder
	first := true
	write := func(m Message) {
		if !first {
			b.WriteByte('\n')
		}
		first = false
		switch m.Kind {
		case KindJoin, KindLeave, KindNotice:
			fmt.Fprintf(&b, "[room] %s", m.Text)
		case KindAssignment:
			fmt.Fprintf(&b, "> %s -> %s (task %s): %s", show(m.From), show(member), m.Task, m.Text)
		case KindDeclination:
			fmt.Fprintf(&b, "> %s declined task %s: %s", show(m.From), m.Task, m.Text)
		default:
			// A post's images are its markers here: the woken seat gets the
			// images themselves as input (Fleet.ImagesFor), every other reader
			// counts them.
			fmt.Fprintf(&b, "> %s: %s", show(m.From), m.MarkerText())
		}
	}
	for _, m := range msgs {
		if addressedBy(m, member, resolve) {
			write(m)
		}
	}
	for _, m := range msgs {
		if !addressedBy(m, member, resolve) {
			write(m)
		}
	}
	return b.String()
}
