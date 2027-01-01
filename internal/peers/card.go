package peers

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Cards to the human (owner clarification 2027-01-01, "@human 的需求实际是
// room say 工具其实需要结构化的对人类用户的输出，方便渲染成卡片"): a seat's
// room_say may carry a RoomCard - a structured question / decision / report
// for the human. The card rides on the Message (`card`, JSON), so every
// surface decides how to show it: the tui2 Room view pins the pending ones in
// an "awaiting your reply" inbox, a text-only surface (the LAN relay) shows
// Flatten's one line, an older node ignores the field.

// CardKind says what a card asks of the human.
type CardKind string

const (
	CardQuestion CardKind = "question" // the seat wants an answer
	CardDecision CardKind = "decision" // the human decides between options
	CardReport   CardKind = "report"   // for information, a reply is optional
	CardBlocked  CardKind = "blocked"  // the seat cannot go on without the human
	CardDone     CardKind = "done"     // the work is finished
)

// Bounds of a card. room_say's validation (internal/tool) applies them and
// refuses the post; a card that reaches the Room is within them.
const (
	CardTitleMaxRunes    = 120
	CardBodyMaxRunes     = 4000
	CardRefMaxRunes      = 200
	CardDeadlineMaxRunes = 40
	CardAsksMax          = 8
	CardAskOptionsMax    = 6
	CardOptionMaxRunes   = 80
	// cardFlattenBodyMaxRunes caps the body in Flatten's one line: the full
	// body stays in the Room log, a text-only surface gets the gist.
	cardFlattenBodyMaxRunes = 400
)

// CardAsk is one question of a card: the question, the options the human
// picks from ("" = a free reply) and the option a plain Enter sends.
type CardAsk struct {
	Q       string   `json:"q"`
	Options []string `json:"options,omitempty"`
	Default string   `json:"default,omitempty"`
}

// RoomCard is the structured part of a message addressed to the human.
type RoomCard struct {
	Kind     CardKind  `json:"kind,omitempty"`
	Title    string    `json:"title"`
	Body     string    `json:"body,omitempty"`
	Asks     []CardAsk `json:"asks,omitempty"`
	Ref      string    `json:"ref,omitempty"`
	Deadline string    `json:"deadline,omitempty"`
}

// Normalize trims a card the way the Room shows it and gives an empty kind
// the default (question). Run it before Validate.
func (c *RoomCard) Normalize() {
	if c == nil {
		return
	}
	c.Kind = CardKind(strings.TrimSpace(string(c.Kind)))
	if c.Kind == "" {
		c.Kind = CardQuestion
	}
	c.Title = strings.TrimSpace(c.Title)
	c.Body = strings.TrimSpace(c.Body)
	c.Ref = strings.TrimSpace(c.Ref)
	c.Deadline = strings.TrimSpace(c.Deadline)
	asks := c.Asks
	c.Asks = nil
	for _, a := range asks {
		a.Q = strings.TrimSpace(a.Q)
		a.Default = strings.TrimSpace(a.Default)
		opts := a.Options
		a.Options = nil
		for _, o := range opts {
			if o = strings.TrimSpace(o); o != "" {
				a.Options = append(a.Options, o)
			}
		}
		c.Asks = append(c.Asks, a)
	}
}

// Equal reports whether two cards hold the same content (nil equals nil; the
// struct holds slices, so == does not apply).
func (c *RoomCard) Equal(o *RoomCard) bool {
	if c == nil || o == nil {
		return c == o
	}
	return c.Kind == o.Kind && c.Title == o.Title && c.Body == o.Body && c.Ref == o.Ref && c.Deadline == o.Deadline &&
		slices.EqualFunc(c.Asks, o.Asks, func(a, b CardAsk) bool {
			return a.Q == b.Q && a.Default == b.Default && slices.Equal(a.Options, b.Options)
		})
}

// Validate reports the first rule a card breaks (nil when it can be posted):
// a title of at most CardTitleMaxRunes, one of the five kinds, every ask with
// a question and at most CardAskOptionsMax options of CardOptionMaxRunes each
// whose default is one of them, and the body / ref / deadline within their
// bounds. An empty kind is the default (question). The messages name the
// field so the model can fix the call.
func (c *RoomCard) Validate() error {
	if c == nil {
		return errors.New("card is required")
	}
	if c.Title == "" {
		return errors.New("card.title is required")
	}
	if n := utf8.RuneCountInString(c.Title); n > CardTitleMaxRunes {
		return fmt.Errorf("card.title is %d runes, at most %d", n, CardTitleMaxRunes)
	}
	switch c.Kind {
	case "", CardQuestion, CardDecision, CardReport, CardBlocked, CardDone:
	default:
		return fmt.Errorf("card.kind %q is not one of question|decision|report|blocked|done", c.Kind)
	}
	if len(c.Asks) > CardAsksMax {
		return fmt.Errorf("card.asks has %d entries, at most %d", len(c.Asks), CardAsksMax)
	}
	for i, a := range c.Asks {
		if a.Q == "" {
			return fmt.Errorf("card.asks[%d].q is required", i)
		}
		if len(a.Options) > CardAskOptionsMax {
			return fmt.Errorf("card.asks[%d] has %d options, at most %d", i, len(a.Options), CardAskOptionsMax)
		}
		for j, o := range a.Options {
			if o == "" {
				return fmt.Errorf("card.asks[%d].options[%d] is empty", i, j)
			}
			if n := utf8.RuneCountInString(o); n > CardOptionMaxRunes {
				return fmt.Errorf("card.asks[%d].options[%d] is %d runes, at most %d", i, j, n, CardOptionMaxRunes)
			}
		}
		switch {
		case a.Default == "":
		case len(a.Options) == 0:
			return fmt.Errorf("card.asks[%d].default %q needs options", i, a.Default)
		case !containsFold(a.Options, a.Default):
			return fmt.Errorf("card.asks[%d].default %q is not one of its options", i, a.Default)
		}
	}
	if n := utf8.RuneCountInString(c.Body); n > CardBodyMaxRunes {
		return fmt.Errorf("card.body is %d runes, at most %d", n, CardBodyMaxRunes)
	}
	if n := utf8.RuneCountInString(c.Ref); n > CardRefMaxRunes {
		return fmt.Errorf("card.ref is %d runes, at most %d", n, CardRefMaxRunes)
	}
	if n := utf8.RuneCountInString(c.Deadline); n > CardDeadlineMaxRunes {
		return fmt.Errorf("card.deadline is %d runes, at most %d", n, CardDeadlineMaxRunes)
	}
	return nil
}

// containsFold reports whether list holds s (case-insensitive).
func containsFold(list []string, s string) bool {
	for _, o := range list {
		if strings.EqualFold(o, s) {
			return true
		}
	}
	return false
}

// Flatten renders the card as the one text a surface without cards shows
// (the LAN relay's DM to a remote member): "[card] <title> - <body> - asks:
// <q> [<a> | <b>]" with the body on one line and the ref / deadline after
// the asks. Never empty: the title is.
func (c *RoomCard) Flatten() string {
	if c == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[card] %s", c.Title)
	if body := oneLine(c.Body); body != "" {
		b.WriteString(" - " + truncateRunes(body, cardFlattenBodyMaxRunes))
	}
	if len(c.Asks) > 0 {
		b.WriteString(" - asks: ")
		for i, a := range c.Asks {
			if i > 0 {
				b.WriteString("; ")
			}
			b.WriteString(a.Q)
			if len(a.Options) > 0 {
				b.WriteString(" [" + strings.Join(a.Options, " | ") + "]")
			}
		}
	}
	if c.Deadline != "" {
		b.WriteString(" - due " + c.Deadline)
	}
	if c.Ref != "" {
		b.WriteString(" - " + c.Ref)
	}
	return b.String()
}

// MentionsHuman reports whether text @mentions the human member ("@human",
// case-insensitive) - the rule a card post must satisfy. @all does not
// count: a card is addressed to the human by name.
func MentionsHuman(text string) bool {
	for _, n := range ParseMentions(text) {
		if strings.EqualFold(n, Human) {
			return true
		}
	}
	return false
}
