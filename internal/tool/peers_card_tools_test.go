package tool

import (
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/peers"
)

// room_say's `card` (owner clarification 2027-01-01, cards to the human): the
// schema, every validation rule (a tool error, nothing posted), the @human
// rule, and the normalized card reaching SayCard.

// cardCall is a room_say input with the given text and card JSON (the card
// object's body, without the braces).
func cardCall(text, card string) string {
	return `{"text":` + quoteJSON(text) + `,"card":{` + card + `}}`
}

func quoteJSON(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func TestPeersRoomSayCardSchema(t *testing.T) {
	reg := newPeersRegistry(t, &fakeFleet{}, "alice", nil)
	schema := schemaMap(t, reg, "room_say")
	props, _ := schema["properties"].(map[string]any)
	card, ok := props["card"].(map[string]any)
	if !ok || card["type"] != "object" {
		t.Fatalf("room_say card property = %v, want an object", props["card"])
	}
	if req, _ := card["required"].([]any); len(req) != 1 || req[0] != "title" {
		t.Fatalf("card.required = %v, want [title]", card["required"])
	}
	inner, _ := card["properties"].(map[string]any)
	kind, _ := inner["kind"].(map[string]any)
	if enum, _ := kind["enum"].([]any); len(enum) != 5 || enum[0] != "question" || enum[4] != "done" {
		t.Fatalf("card.kind.enum = %v, want the five kinds", kind["enum"])
	}
	asks, _ := inner["asks"].(map[string]any)
	items, _ := asks["items"].(map[string]any)
	if req, _ := items["required"].([]any); len(req) != 1 || req[0] != "q" {
		t.Fatalf("card.asks.items.required = %v, want [q]", items["required"])
	}
	for _, field := range []string{"title", "body", "ref", "deadline"} {
		if p, _ := inner[field].(map[string]any); p["type"] != "string" {
			t.Errorf("card.%s = %v, want a string", field, inner[field])
		}
	}
	// The card is optional and so is text (required unless close_card is
	// given): the schema requires nothing.
	if req, _ := schema["required"].([]any); len(req) != 0 {
		t.Fatalf("room_say required = %v, want none", schema["required"])
	}
	closeCard, ok := props["close_card"].(map[string]any)
	if !ok || closeCard["type"] != "integer" {
		t.Fatalf("room_say close_card property = %v, want an integer", props["close_card"])
	}
	if desc := mustPeersTool(t, reg, "room_say").Description(); !strings.Contains(desc, "card") || !strings.Contains(desc, "@human") {
		t.Fatalf("the description must explain the card and its @human rule: %q", desc)
	}
	// The card description carries the lifecycle rule (owner ask 2027-01-02):
	// blocking decisions only, plain text for status, close_card, chat replies
	// archive, deadlines expire.
	for _, rule := range []string{"genuinely blocking", "plain text", "close_card", "reply in chat", "deadline"} {
		if desc, _ := card["description"].(string); !strings.Contains(desc, rule) {
			t.Errorf("card.description lacks %q: %q", rule, desc)
		}
	}
}

func TestPeersRoomSayCardValidation(t *testing.T) {
	long := func(n int) string { return strings.Repeat("x", n) }
	cases := []struct {
		name string
		card string
		want string
	}{
		{"no title", `"kind":"question"`, "card.title is required"},
		{"blank title", `"title":"   "`, "card.title is required"},
		{"title too long", `"title":"` + long(121) + `"`, "card.title is 121 runes, at most 120"},
		{"unknown kind", `"title":"t","kind":"urgent"`, `card.kind "urgent" is not one of question|decision|report|blocked|done`},
		{"ask without q", `"title":"t","asks":[{"options":["a"]}]`, "card.asks[0].q is required"},
		{"second ask without q", `"title":"t","asks":[{"q":"ok"},{"q":" "}]`, "card.asks[1].q is required"},
		{"too many options", `"title":"t","asks":[{"q":"q","options":["1","2","3","4","5","6","7"]}]`, "card.asks[0] has 7 options, at most 6"},
		{"option too long", `"title":"t","asks":[{"q":"q","options":["` + long(81) + `"]}]`, "card.asks[0].options[0] is 81 runes, at most 80"},
		{"default not an option", `"title":"t","asks":[{"q":"q","options":["a","b"],"default":"c"}]`, `card.asks[0].default "c" is not one of its options`},
		{"default without options", `"title":"t","asks":[{"q":"q","default":"a"}]`, `card.asks[0].default "a" needs options`},
		{"too many asks", `"title":"t","asks":[` + strings.Repeat(`{"q":"q"},`, 8) + `{"q":"q"}]`, "card.asks has 9 entries, at most 8"},
		{"body too long", `"title":"t","body":"` + long(4001) + `"`, "card.body is 4001 runes, at most 4000"},
		{"ref too long", `"title":"t","ref":"` + long(201) + `"`, "card.ref is 201 runes, at most 200"},
		{"deadline too long", `"title":"t","deadline":"` + long(41) + `"`, "card.deadline is 41 runes, at most 40"},
	}
	fleet := &fakeFleet{}
	reg := newPeersRegistry(t, fleet, "alice", nil)
	for _, tc := range cases {
		res := runPeersTool(t, reg, "room_say", cardCall("@human look", tc.card))
		wantErrResult(t, res, tc.want)
	}
	if len(fleet.sayCards) != 0 || len(fleet.said) != 0 || len(fleet.replies) != 0 {
		t.Fatalf("an invalid card must post nothing: cards=%v said=%v replied=%v", fleet.sayCards, fleet.said, fleet.replies)
	}
	// Every boundary value is accepted: the maxima are inclusive.
	atMax := `"title":"` + long(120) + `","kind":"done","body":"` + long(4000) + `","ref":"` + long(200) + `","deadline":"` + long(40) + `","asks":[` +
		strings.Repeat(`{"q":"`+long(1)+`","options":["`+long(80)+`"],"default":"`+long(80)+`"},`, 7) + `{"q":"last"}]`
	decodePeersOK(t, runPeersTool(t, reg, "room_say", cardCall("@human look", atMax)), &roomSayResult{})
	if len(fleet.sayCards) != 1 {
		t.Fatalf("a card within every bound must be posted: %v", fleet.sayCards)
	}
}

func TestPeersRoomSayCardNeedsHumanMention(t *testing.T) {
	fleet := &fakeFleet{}
	reg := newPeersRegistry(t, fleet, "alice", nil)
	card := `"title":"Which branch?"`
	for _, text := range []string{"which branch?", "@bob which branch?", "@all which branch?"} {
		wantErrResult(t, runPeersTool(t, reg, "room_say", cardCall(text, card)), "card requires mentioning @human")
	}
	if len(fleet.sayCards) != 0 || len(fleet.said) != 0 {
		t.Fatalf("a card without @human must post nothing: cards=%v said=%v", fleet.sayCards, fleet.said)
	}
	// The mention is case-insensitive and may come from `mentions` instead
	// of the text (withMentions adds it before the rule runs).
	for _, input := range []string{
		cardCall("@Human which branch?", card),
		`{"text":"which branch?","mentions":["human"],"card":{` + card + `}}`,
	} {
		decodePeersOK(t, runPeersTool(t, reg, "room_say", input), &roomSayResult{})
	}
	if len(fleet.sayCards) != 2 {
		t.Fatalf("two cards addressed to the human must be posted: %v", fleet.sayCards)
	}
	// The card's own rules are reported before the @human rule (the field
	// error is the one the model can act on first).
	wantErrResult(t, runPeersTool(t, reg, "room_say", cardCall("no mention", `"title":" "`)), "card.title is required")
}

func TestPeersRoomSayCardPostsNormalized(t *testing.T) {
	at := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	fleet := &fakeFleet{sayMsg: peers.Message{ID: 7, At: at, From: "alice", Kind: peers.KindPost}}
	reg := newPeersRegistry(t, fleet, "alice", nil)
	input := `{"text":"@human please pick","reply_to":3,"card":{"title":"  Which branch?  ","body":" **main** or dev ","asks":[{"q":" Branch? ","options":[" main ","dev "],"default":"main"}],"ref":" PR 42 ","deadline":" Fri "}}`
	var out roomSayResult
	decodePeersOK(t, runPeersTool(t, reg, "room_say", input), &out)
	if !out.OK || out.ID != 7 {
		t.Fatalf("room_say result = %+v, want ok id 7", out)
	}
	if len(fleet.sayCards) != 1 || len(fleet.said) != 0 || len(fleet.replies) != 0 {
		t.Fatalf("a card post goes through SayCard only: cards=%v said=%v replied=%v", fleet.sayCards, fleet.said, fleet.replies)
	}
	got := fleet.sayCards[0]
	if got.agent != "alice" || got.text != "@human please pick" || got.inReplyTo != 3 {
		t.Fatalf("SayCard call = %+v, want alice / the text / reply_to 3", got)
	}
	want := &peers.RoomCard{Kind: peers.CardQuestion, Title: "Which branch?", Body: "**main** or dev",
		Asks: []peers.CardAsk{{Q: "Branch?", Options: []string{"main", "dev"}, Default: "main"}}, Ref: "PR 42", Deadline: "Fri"}
	if !got.card.Equal(want) {
		t.Fatalf("posted card = %+v, want the trimmed card with the default kind: %+v", got.card, want)
	}
	// A guard refusal is verbatim, as for every post.
	refusal := "guard: human input needed - the agents have been talking without doing anything for 6 messages; post in the Room or /continue"
	fleet.mu.Lock()
	fleet.sayErr = &cardRefusal{refusal}
	fleet.mu.Unlock()
	res := runPeersTool(t, reg, "room_say", cardCall("@human pick", `"title":"t"`))
	if !res.IsError || res.Content != refusal {
		t.Fatalf("guard refusal = %q, want it verbatim", res.Content)
	}
	fleet.mu.Lock()
	fleet.sayErr = nil
	fleet.mu.Unlock()
	// Plain posts and replies are unchanged by the card (the fake recorded
	// the refused call too, as it does for a refused Say).
	cards := len(fleet.sayCards)
	decodePeersOK(t, runPeersTool(t, reg, "room_say", `{"text":"plain post"}`), &out)
	decodePeersOK(t, runPeersTool(t, reg, "room_say", `{"text":"@human a reply","reply_to":9}`), &out)
	if len(fleet.said) != 1 || len(fleet.replies) != 1 || fleet.replies[0].inReplyTo != 9 || len(fleet.sayCards) != cards {
		t.Fatalf("plain posts must not become cards: said=%v replied=%v cards=%v", fleet.said, fleet.replies, fleet.sayCards)
	}
	// A null card is no card.
	decodePeersOK(t, runPeersTool(t, reg, "room_say", `{"text":"@human no card","card":null}`), &out)
	if len(fleet.sayCards) != cards || len(fleet.said) != 2 {
		t.Fatalf("card:null must post plainly: said=%v cards=%v", fleet.said, fleet.sayCards)
	}
}

type cardRefusal struct{ msg string }

func (e *cardRefusal) Error() string { return e.msg }

// close_card (owner ask 2027-01-02): the author closes its own card through
// ResolveCard with nothing posted; another agent's attempt is the Room's
// refusal, verbatim and as a tool error.
func TestPeersRoomSayCloseCard(t *testing.T) {
	fleet := &fakeFleet{}
	reg := newPeersRegistry(t, fleet, "alice", nil)
	var out roomSayResult
	decodePeersOK(t, runPeersTool(t, reg, "room_say", `{"close_card":11}`), &out)
	if !out.OK || out.Closed != 11 || out.ID != 0 {
		t.Fatalf("close_card result = %+v, want ok closed 11 and no post id", out)
	}
	// An empty text is no text: the call still closes and posts nothing.
	decodePeersOK(t, runPeersTool(t, reg, "room_say", `{"close_card":11,"text":"  "}`), &out)
	if len(fleet.resolved) != 2 || fleet.resolved[0] != (resolveCall{agent: "alice", id: 11}) || fleet.resolved[1].id != 11 {
		t.Fatalf("ResolveCard calls = %v, want alice closing 11 twice", fleet.resolved)
	}
	if len(fleet.said) != 0 || len(fleet.sayCards) != 0 || len(fleet.replies) != 0 {
		t.Fatalf("close_card must post nothing: said=%v cards=%v replied=%v", fleet.said, fleet.sayCards, fleet.replies)
	}
	// The Room's refusal is verbatim: another agent may not close the card.
	refusal := "peers: card 11 was posted by alice; only its author may close it"
	fleet.mu.Lock()
	fleet.resolveErr = &cardRefusal{refusal}
	fleet.mu.Unlock()
	bob := newPeersRegistry(t, fleet, "bob", nil)
	res := runPeersTool(t, bob, "room_say", `{"close_card":11}`)
	if !res.IsError || res.Content != refusal {
		t.Fatalf("another agent's close_card = %+v, want the refusal verbatim", res)
	}
	if len(fleet.resolved) != 3 || fleet.resolved[2].agent != "bob" {
		t.Fatalf("the refused call reaches the Room as bob's: %v", fleet.resolved)
	}
	fleet.mu.Lock()
	fleet.resolveErr = nil
	fleet.mu.Unlock()
	// A text or a card in the same call would be lost (nothing is posted):
	// refused before the Room sees it.
	for _, input := range []string{
		`{"close_card":11,"text":"closing"}`,
		`{"close_card":11,"card":{"title":"t"}}`,
		`{"close_card":-1}`,
	} {
		res := runPeersTool(t, reg, "room_say", input)
		if !res.IsError || !strings.Contains(res.Content, "close_card") {
			t.Errorf("close_card with %s = %+v, want a close_card error", input, res)
		}
	}
	if len(fleet.resolved) != 3 {
		t.Fatalf("a refused close_card must not reach the Room: %v", fleet.resolved)
	}
	// close_card absent (or zero): text is still required.
	wantErrResult(t, runPeersTool(t, reg, "room_say", `{"close_card":0}`), "missing required parameter: text")
}
