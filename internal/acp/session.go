package acp

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Session struct {
	ID         string
	CWD        string
	MCPServers []MCPServer
	CreatedAt  time.Time
	Cancel     func()
	mcpManager *MCPManager
	saveDir    string

	// mode is the session's permission mode in canonical-id form ("" until
	// one is chosen for it); title is what session/list and the client show.
	mode  string
	title string

	conversation []Message
	mu           sync.Mutex

	runActive bool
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
	return deriveSessionTitle(s.conversation)
}

// EnsureTitle derives and stores the title from the first user message once
// there is one. It reports whether the title is new, i.e. the client has not
// been told about it yet.
func (s *Session) EnsureTitle() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.title != "" {
		return s.title, false
	}
	title := deriveSessionTitle(s.conversation)
	if title == "" {
		return "", false
	}
	s.title = title
	return title, true
}

const sessionTitleMaxRunes = 60

// deriveSessionTitle titles a conversation by its first user text: the first
// non-empty line, capped, with runs of whitespace collapsed.
func deriveSessionTitle(msgs []Message) string {
	for _, m := range msgs {
		if m.Role != "user" {
			continue
		}
		for _, b := range m.Content {
			if b.Type != "" && b.Type != "text" {
				continue
			}
			for _, line := range strings.Split(b.Text, "\n") {
				line = strings.Join(strings.Fields(line), " ")
				if line == "" {
					continue
				}
				if r := []rune(line); len(r) > sessionTitleMaxRunes {
					return string(r[:sessionTitleMaxRunes]) + "..."
				}
				return line
			}
		}
	}
	return ""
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
	ID         string      `json:"id"`
	CWD        string      `json:"cwd"`
	CreatedAt  time.Time   `json:"createdAt"`
	UpdatedAt  time.Time   `json:"updatedAt"`
	Messages   []Message   `json:"messages"`
	MCPServers []MCPServer `json:"mcpServers,omitempty"`
	Mode       string      `json:"mode,omitempty"`
	Title      string      `json:"title,omitempty"`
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
		ID:         s.ID,
		CWD:        s.CWD,
		CreatedAt:  s.CreatedAt,
		UpdatedAt:  time.Now(),
		Messages:   s.conversation,
		MCPServers: s.MCPServers,
		Mode:       s.mode,
		Title:      s.title,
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
	return &Session{
		ID:           sd.ID,
		CWD:          sd.CWD,
		CreatedAt:    sd.CreatedAt,
		MCPServers:   sd.MCPServers,
		mode:         sd.Mode,
		title:        sd.Title,
		conversation: sd.Messages,
	}, nil
}
