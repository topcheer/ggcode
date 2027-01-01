package peers

import (
	"encoding/json"
	"strings"
	"testing"
)

// Cards to the human (card.go): the JSON round trip of a card on a Message
// and on a room_post payload (and an older line without one), Normalize,
// Flatten, MentionsHuman, Room.PostCard and Fleet.SayCard.

func TestRoomCardJSONRoundTrip(t *testing.T) {
	card := &RoomCard{Kind: CardDecision, Title: "Which branch?", Body: "**main** or dev",
		Asks: []CardAsk{{Q: "Branch?", Options: []string{"main", "dev"}, Default: "main"}, {Q: "Anything else?"}},
		Ref:  "PR 42", Deadline: "Fri"}
	m := Message{ID: 7, From: "alpha", Kind: KindPost, Text: "@human which branch?", Mentions: []string{"human"}, InReplyTo: 3, Card: card}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var back Message
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back.Card == nil || !back.Card.Equal(card) || back.ID != 7 || back.InReplyTo != 3 {
		t.Fatalf("card round trip = %+v (raw %s)", back, raw)
	}
	// The wire names are the tool's: kind, title, body, asks[].q/options/default, ref, deadline.
	for _, want := range []string{`"card":{`, `"kind":"decision"`, `"title":"Which branch?"`, `"body":"**main** or dev"`,
		`"asks":[{"q":"Branch?","options":["main","dev"],"default":"main"},{"q":"Anything else?"}]`, `"ref":"PR 42"`, `"deadline":"Fri"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("wire form lacks %s: %s", want, raw)
		}
	}
	// A message without a card carries no field, and an older line (no card
	// key) decodes with none: the field is backward compatible both ways.
	plain, _ := json.Marshal(Message{ID: 1, From: "human", Kind: KindPost, Text: "hi"})
	if strings.Contains(string(plain), "card") {
		t.Fatalf("a message without a card must not carry the key: %s", plain)
	}
	var old Message
	if err := json.Unmarshal([]byte(`{"id":2,"at":"2027-01-01T00:00:00Z","from":"alpha","kind":"post","text":"x","unknown_future_field":true}`), &old); err != nil || old.Card != nil {
		t.Fatalf("an older line must decode without a card: %v %+v", err, old)
	}
	// The room_post payload carries the same card (the tunnel aliases the type).
	data := roomPostData(m)
	if data.Card == nil || !data.Card.Equal(card) || data.InReplyTo != 3 {
		t.Fatalf("room_post payload = %+v", data)
	}
	praw, _ := json.Marshal(data)
	if !strings.Contains(string(praw), `"card":{"kind":"decision","title":"Which branch?"`) {
		t.Fatalf("room_post wire form: %s", praw)
	}
	if d := roomPostData(Message{From: "human", Kind: KindPost, Text: "hi"}); d.Card != nil {
		t.Fatalf("a plain message's payload must have no card: %+v", d)
	}
}

func TestRoomCardNormalizeAndValidate(t *testing.T) {
	c := &RoomCard{Title: "  Pick  ", Body: " body ", Ref: " r ", Deadline: " d ",
		Asks: []CardAsk{{Q: " Q? ", Options: []string{" a ", " ", "b"}, Default: " a "}}}
	c.Normalize()
	want := RoomCard{Kind: CardQuestion, Title: "Pick", Body: "body", Ref: "r", Deadline: "d",
		Asks: []CardAsk{{Q: "Q?", Options: []string{"a", "b"}, Default: "a"}}}
	if !c.Equal(&want) {
		t.Fatalf("Normalize = %+v, want %+v", *c, want)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("a normalized card must validate: %v", err)
	}
	// Validate does not need Normalize first: blank fields read as empty.
	if err := (&RoomCard{Kind: CardDone, Title: "t"}).Validate(); err != nil {
		t.Fatalf("an empty kind is the default: %v", err)
	}
	for _, k := range []CardKind{CardQuestion, CardDecision, CardReport, CardBlocked, CardDone} {
		if err := (&RoomCard{Kind: k, Title: "t"}).Validate(); err != nil {
			t.Errorf("kind %s must be accepted: %v", k, err)
		}
	}
	if err := (*RoomCard)(nil).Validate(); err == nil || err.Error() != "card is required" {
		t.Fatalf("a nil card must be refused: %v", err)
	}
	// The default matches an option case-insensitively.
	if err := (&RoomCard{Title: "t", Asks: []CardAsk{{Q: "q", Options: []string{"Main"}, Default: "main"}}}).Validate(); err != nil {
		t.Fatalf("a default is one of the options regardless of case: %v", err)
	}
}

func TestRoomCardFlatten(t *testing.T) {
	cases := []struct {
		card *RoomCard
		want string
	}{
		{&RoomCard{Title: "Only a title"}, "[card] Only a title"},
		{&RoomCard{Title: "T", Body: "**bold**\nsecond line"}, "[card] T - **bold** second line"},
		{&RoomCard{Title: "T", Asks: []CardAsk{{Q: "Which?", Options: []string{"a", "b"}, Default: "a"}}}, "[card] T - asks: Which? [a | b]"},
		{&RoomCard{Title: "T", Asks: []CardAsk{{Q: "Free?"}, {Q: "Second?", Options: []string{"x"}}}}, "[card] T - asks: Free?; Second? [x]"},
		{&RoomCard{Title: "T", Body: "b", Asks: []CardAsk{{Q: "q", Options: []string{"a"}}}, Ref: "PR 42", Deadline: "Fri"}, "[card] T - b - asks: q [a] - due Fri - PR 42"},
		{nil, ""},
	}
	for _, tc := range cases {
		if got := tc.card.Flatten(); got != tc.want {
			t.Errorf("Flatten(%+v) = %q, want %q", tc.card, got, tc.want)
		}
	}
	// A long body is cut for the text-only surface; the title never is.
	long := &RoomCard{Title: strings.Repeat("t", 120), Body: strings.Repeat("b", 1000)}
	got := long.Flatten()
	if !strings.HasSuffix(got, "…") || !strings.HasPrefix(got, "[card] "+strings.Repeat("t", 120)) {
		t.Fatalf("a long body must be cut after the full title: %d runes", len([]rune(got)))
	}
}

func TestMentionsHuman(t *testing.T) {
	for _, yes := range []string{"@human look", "please @Human", "x @human: yes", "mail@example.com @human"} {
		if !MentionsHuman(yes) {
			t.Errorf("%q mentions the human", yes)
		}
	}
	for _, no := range []string{"@bob look", "@all hands", "@humane no", "plain", ""} {
		if MentionsHuman(no) {
			t.Errorf("%q does not mention the human", no)
		}
	}
}

func TestRoomPostCardAndSayCard(t *testing.T) {
	f, _, _ := newTestFleet(t, 20)
	home, _ := f.Build(AgentSpec{Name: "alice"})
	if _, err := f.Spawn(AgentSpec{Name: "alice", Role: "dev", Workspace: "/ws/alice", Home: true}, home, "glm-5"); err != nil {
		t.Fatal(err)
	}
	card := &RoomCard{Kind: CardQuestion, Title: "Which branch?", Asks: []CardAsk{{Q: "Branch?", Options: []string{"main", "dev"}, Default: "main"}}}
	m, err := f.SayCard("alice", "@human which branch?", card, 0)
	if err != nil {
		t.Fatal(err)
	}
	if m.ID == 0 || m.Card == nil || !m.Card.Equal(card) || m.InReplyTo != 0 || m.Mentions[0] != Human {
		t.Fatalf("SayCard posted = %+v", m)
	}
	// The card persists through the log (replay) like every other field.
	r, err := OpenRoomAt(f.room.path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	msgs := r.Messages()
	if len(msgs) == 0 || msgs[len(msgs)-1].Card == nil || msgs[len(msgs)-1].Card.Title != "Which branch?" {
		t.Fatalf("the card must be in the replayed log: %+v", msgs)
	}
	// A threaded card post carries in_reply_to; an unknown id is refused
	// like PostReply and posts nothing.
	q, _ := f.Room().Post(Human, "@alice before this", KindPost)
	threaded, err := f.SayCard("alice", "@human answering you", card, q.ID)
	if err != nil || threaded.InReplyTo != q.ID || threaded.Card == nil {
		t.Fatalf("a threaded card = %+v, %v", threaded, err)
	}
	before := len(f.Room().Messages())
	if _, err := f.SayCard("alice", "@human nope", card, 9999); err == nil || !strings.Contains(err.Error(), "no message 9999") {
		t.Fatalf("an unknown reply target must be refused: %v", err)
	}
	if len(f.Room().Messages()) != before {
		t.Fatal("a refused card post must append nothing")
	}
	// The guard refusal is Say's (verbatim, nothing posted).
	for i := 0; i < 20; i++ {
		if _, err := f.Say("alice", "ping @bob"); err != nil {
			break
		}
	}
	if !f.guard.Tripped() {
		t.Fatal("the guard must trip after the agent's run of posts")
	}
	before = len(f.Room().Messages())
	if _, err := f.SayCard("alice", "@human still there?", card, 0); err == nil || !strings.Contains(err.Error(), "human input needed") {
		t.Fatalf("a tripped guard must refuse a card post: %v", err)
	}
	if len(f.Room().Messages()) != before {
		t.Fatal("the refused card post must not reach the Room")
	}
	// A human post lifts the guard; the sink's room_post event carries the
	// card to the clients.
	sink := &recordingSink{}
	f.SetEventSink(sink.record)
	if _, err := f.HumanSay("go on"); err != nil {
		t.Fatal(err)
	}
	if f.guard.Tripped() {
		t.Fatal("a human post must lift the guard")
	}
	sink.take()
	m2, err := f.SayCard("alice", "@human again?", card, 0)
	if err != nil {
		t.Fatal(err)
	}
	var post *RoomPostData
	for _, ev := range sink.take() {
		if d, ok := ev.Data.(RoomPostData); ok && ev.Cursor == m2.ID {
			post = &d
		}
	}
	if post == nil || post.Card == nil || post.Card.Title != "Which branch?" {
		t.Fatalf("the room_post event must carry the card: %+v", post)
	}
}
