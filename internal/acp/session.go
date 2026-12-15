package acp

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/provider"
	coreSession "github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/util"
)

type Session struct {
	ID         string
	CWD        string
	MCPServers []MCPServer
	CreatedAt  time.Time
	Cancel     func()
	mcpManager *MCPManager
	// runtime is what the session runs on (tool scope, skills, sub-agents).
	// The handler sets it when it sets the session up; it is nil for a loop
	// that was built by hand.
	runtime *SessionRuntime
	saveDir string

	// mode is the session's permission mode in canonical-id form ("" until
	// one is chosen for it); title is what session/list and the client show.
	mode  string
	title string
	// titleByClient is set when the client named the session: a title the
	// agent generates never replaces it.
	titleByClient bool
	// assistantTurns is how many turns ended with a reply. A generated title
	// is only refined while the session is new.
	assistantTurns int

	// selection is the vendor/endpoint/model the client chose for the
	// session; nil while the session follows the process configuration.
	selection *ModelSelection
	// effort is the thought level the client chose ("" = the model's own
	// adaptive level); nil while the endpoint's configured level applies.
	effort *string

	// usage is the session's token accounting: across turns and restarts.
	usage usageState

	// refusals is the session's refusal rules (refusal_rules.go), saved with
	// the conversation.
	refusals []coreSession.RefusalRule

	conversation []Message
	mu           sync.Mutex

	runActive bool
}

// ModelSelection is the vendor, endpoint and model a session runs on.
type ModelSelection struct {
	Vendor   string `json:"vendor"`
	Endpoint string `json:"endpoint"`
	Model    string `json:"model"`
}

type Message struct {
	Role    string
	Content []ContentBlock
}

func NewSession(cwd string, mcpServers []MCPServer) *Session {
	id := generateSessionID()
	return &Session{
		ID:         id,
		CWD:        cwd,
		MCPServers: mcpServers,
		CreatedAt:  time.Now(),
	}
}

func (s *Session) SetSaveDir(dir string) {
	s.saveDir = dir
}

// Mode is the permission mode chosen for the session, in canonical-id form,
// or "" when none was chosen yet (the configured default then applies).
func (s *Session) Mode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mode
}

func (s *Session) SetMode(mode string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mode = mode
}

// Selection is the model selection the client chose for the session, or nil
// while the session follows the process configuration.
func (s *Session) Selection() *ModelSelection {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.selection == nil {
		return nil
	}
	sel := *s.selection
	return &sel
}

func (s *Session) SetSelection(sel ModelSelection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.selection = &sel
}

// ReasoningEffort is the thought level the client chose: "" for the model's
// adaptive level. Nil means no level was chosen, and the one configured for
// the endpoint applies.
func (s *Session) ReasoningEffort() *string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.effort == nil {
		return nil
	}
	effort := *s.effort
	return &effort
}

func (s *Session) SetReasoningEffort(effort string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.effort = &effort
}

// SetCWD moves the session to the directory the client loaded it in.
func (s *Session) SetCWD(cwd string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cwd != "" {
		s.CWD = cwd
	}
}

// Title is the session's title: the stored one, else one derived from the
// first user message, else "".
func (s *Session) Title() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.title != "" {
		return s.title
	}
	return titleFromMessages(s.conversation)
}

// EnsureTitle gives the session its title from the first user message once
// there is one. It reports whether the title is new, i.e. the client has not
// been told about it yet.
func (s *Session) EnsureTitle() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.title != "" {
		return s.title, false
	}
	title := titleFromMessages(s.conversation)
	if title == "" {
		return "", false
	}
	s.title = title
	return title, true
}

// RefineTitle does what the interactive app does when the first run of a
// session has ended: a title that says nothing about the task ("hi", "test",
// or none at all) is replaced by the cleaned-up first message, and failing
// that by a summary of the run. It reports whether the title changed.
func (s *Session) RefineTitle(toolCalls int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.assistantTurns++
	if s.titleByClient || s.assistantTurns > 1 {
		return false
	}
	first := firstUserText(s.conversation)
	if first == "" {
		return false
	}
	summary := ""
	if toolCalls > 0 {
		summary = fmt.Sprintf("Agent task (%d tool calls)", toolCalls)
	}
	newTitle := agentruntime.RefineTitleAfterRun(s.title, first, summary)
	if newTitle == "" || newTitle == s.title {
		return false
	}
	s.title = newTitle
	return true
}

// SetTitleByClient stores the title the client gave the session. From here on
// the agent leaves the title alone: a client's name outranks a generated one.
func (s *Session) SetTitleByClient(title string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.title = title
	s.titleByClient = true
}

// clientTitleMaxRunes caps a title the client sends.
const clientTitleMaxRunes = 120

var titleWhitespace = regexp.MustCompile(`\s+`)

// normalizeTitle prepares a client-supplied title for storage: surrounding
// whitespace goes, line breaks and runs of blanks become one space, and long
// titles are cut. It returns "" when nothing is left, which the caller
// rejects: a session cannot go back to having no title.
func normalizeTitle(title string) string {
	title = strings.TrimSpace(titleWhitespace.ReplaceAllString(title, " "))
	if title == "" {
		return ""
	}
	return util.Truncate(title, clientTitleMaxRunes)
}

// titleFromMessages titles a conversation by its first user text, the way
// the interactive app titles a session (agentruntime.GenerateTitle strips
// code, links and markup and keeps the first sentence). "" when there is no
// such text or it says too little for a title.
func titleFromMessages(msgs []Message) string {
	first := firstUserText(msgs)
	if first == "" {
		return ""
	}
	return agentruntime.GenerateTitle(first)
}

// firstUserText is the text of the first user message that has any.
func firstUserText(msgs []Message) string {
	for _, m := range msgs {
		if m.Role != "user" {
			continue
		}
		for _, b := range m.Content {
			if b.Type != "" && b.Type != "text" {
				continue
			}
			if text := strings.TrimSpace(b.Text); text != "" {
				return text
			}
		}
	}
	return ""
}

// UsageRecord is the usage one model accumulated in a session. The cost of a
// session is the sum over its records, each at its model's rate.
type UsageRecord struct {
	Vendor   string              `json:"vendor"`
	Endpoint string              `json:"endpoint"`
	Model    string              `json:"model"`
	Usage    provider.TokenUsage `json:"usage"`
}

// usageState is a session's token accounting. It lives on the session, not on
// the agent: an ACP turn builds its own agent, and the figures a client sees
// (context in use, cumulative cost) must carry over from turn to turn.
type usageState struct {
	Records     []UsageRecord `json:"records,omitempty"`
	ContextUsed int           `json:"contextUsed,omitempty"`
	ContextSize int           `json:"contextSize,omitempty"`
}

// UsageSnapshot is what a usage_update reports.
type UsageSnapshot struct {
	// Total is the session's token usage across its turns.
	Total provider.TokenUsage
	// Cost is the session's cost in USD, or nil while none of its models has
	// a metered rate (a subscription has no per-token price to add up).
	Cost *float64
	// ContextUsed and ContextSize are the context figures reported last.
	ContextUsed int
	ContextSize int
}

// usageCostUSD prices a usage at its model's rate. A test replaces it to
// exercise the metered path: the built-in pricing table has no metered model.
var usageCostUSD = agentruntime.UsageCostUSD

// AddUsage books a model's usage of one LLM response onto the session.
func (s *Session) AddUsage(vendor, endpoint, model string, usage provider.TokenUsage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.usage.Records {
		r := &s.usage.Records[i]
		if r.Vendor == vendor && r.Endpoint == endpoint && r.Model == model {
			r.Usage = r.Usage.Add(usage)
			return
		}
	}
	s.usage.Records = append(s.usage.Records, UsageRecord{Vendor: vendor, Endpoint: endpoint, Model: model, Usage: usage})
}

// SetContextUsage records the context figures the session reports last.
func (s *Session) SetContextUsage(used, size int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.usage.ContextUsed = used
	s.usage.ContextSize = size
}

// UsageSnapshot sums up the session's usage and cost.
func (s *Session) UsageSnapshot() UsageSnapshot {
	s.mu.Lock()
	records := append([]UsageRecord(nil), s.usage.Records...)
	snap := UsageSnapshot{ContextUsed: s.usage.ContextUsed, ContextSize: s.usage.ContextSize}
	s.mu.Unlock()

	var cost float64
	metered := false
	for _, r := range records {
		snap.Total = snap.Total.Add(r.Usage)
		if usd, ok := usageCostUSD(r.Vendor, r.Endpoint, r.Model, r.Usage); ok {
			cost += usd
			metered = true
		}
	}
	if metered {
		snap.Cost = &cost
	}
	return snap
}

func (s *Session) SaveDir() string {
	return s.saveDir
}

func (s *Session) AddMessage(role string, content []ContentBlock) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.conversation = append(s.conversation, Message{
		Role:    role,
		Content: content,
	})
}

func (s *Session) Messages() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Message, len(s.conversation))
	copy(out, s.conversation)
	return out
}

func (s *Session) ReplaceConversation(msgs []Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.conversation = make([]Message, len(msgs))
	copy(s.conversation, msgs)
}

func (s *Session) SetCancel(cancel func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Cancel = cancel
}

func (s *Session) DoCancel() {
	s.mu.Lock()
	cancel := s.Cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Session) TryBeginRun() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runActive {
		return false
	}
	s.runActive = true
	return true
}

func (s *Session) EndRun() {
	s.mu.Lock()
	s.runActive = false
	s.mu.Unlock()
}

func validSessionID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func generateSessionID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

type SessionData struct {
	ID              string                    `json:"id"`
	CWD             string                    `json:"cwd"`
	CreatedAt       time.Time                 `json:"createdAt"`
	UpdatedAt       time.Time                 `json:"updatedAt"`
	Messages        []Message                 `json:"messages"`
	MCPServers      []MCPServer               `json:"mcpServers,omitempty"`
	Mode            string                    `json:"mode,omitempty"`
	Title           string                    `json:"title,omitempty"`
	TitleByClient   bool                      `json:"titleByClient,omitempty"`
	Model           *ModelSelection           `json:"model,omitempty"`
	ReasoningEffort *string                   `json:"reasoningEffort,omitempty"`
	Usage           *usageState               `json:"usage,omitempty"`
	Refusals        []coreSession.RefusalRule `json:"refusals,omitempty"`
}

func (s *Session) HasMessages() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.conversation) > 0
}

func (s *Session) Save(dir string) error {
	if !validSessionID(s.ID) {
		return fmt.Errorf("invalid session id %q: refusing to write outside the session store", s.ID)
	}
	s.mu.Lock()
	hasMessages := len(s.conversation) > 0
	s.mu.Unlock()

	path := filepath.Join(dir, s.ID+".json")

	if !hasMessages {
		err := os.Remove(path)
		if err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("removing empty session file: %w", err)
		}
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	data := SessionData{
		ID:              s.ID,
		CWD:             s.CWD,
		CreatedAt:       s.CreatedAt,
		UpdatedAt:       time.Now(),
		Messages:        s.conversation,
		MCPServers:      s.MCPServers,
		Mode:            s.mode,
		Title:           s.title,
		TitleByClient:   s.titleByClient,
		Model:           s.selection,
		ReasoningEffort: s.effort,
		Refusals:        append([]coreSession.RefusalRule(nil), s.refusals...),
	}

	if len(s.usage.Records) > 0 || s.usage.ContextSize > 0 {
		usage := s.usage
		usage.Records = append([]UsageRecord(nil), s.usage.Records...)
		data.Usage = &usage
	}

	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return fmt.Errorf("creating session file: %w", err)
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("encoding session: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("closing session file: %w", err)
	}
	return os.Rename(tmp, path)
}

func LoadSession(dir, id string) (*Session, error) {
	if !validSessionID(id) {
		return nil, fmt.Errorf("invalid session id %q", id)
	}
	path := filepath.Join(dir, id+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading session file: %w", err)
	}
	var sd SessionData
	if err := json.Unmarshal(data, &sd); err != nil {
		return nil, fmt.Errorf("decoding session: %w", err)
	}
	if !validSessionID(sd.ID) {
		return nil, fmt.Errorf("session file contains invalid id %q", sd.ID)
	}
	s := &Session{
		ID:            sd.ID,
		CWD:           sd.CWD,
		CreatedAt:     sd.CreatedAt,
		MCPServers:    sd.MCPServers,
		mode:          sd.Mode,
		title:         sd.Title,
		titleByClient: sd.TitleByClient,
		selection:     sd.Model,
		effort:        sd.ReasoningEffort,
		conversation:  sd.Messages,
		refusals:      append([]coreSession.RefusalRule(nil), sd.Refusals...),
	}
	if sd.Usage != nil {
		s.usage = *sd.Usage
	}
	// A stored session has had its replies: its title is not refined again.
	for _, m := range s.conversation {
		if m.Role == "assistant" {
			s.assistantTurns++
		}
	}
	return s, nil
}
