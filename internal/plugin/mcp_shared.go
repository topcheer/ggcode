package plugin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/mcp"
)

// Shared MCP server instances (one server process per distinct config).
//
// Every MCPManager used to own one transport per configured server, and a
// Room host builds one manager per seat: 35 seats x 7 servers were 245 child
// processes (941 with their children) on the surveyed host, 35 copies of
// each `npm exec`, `uvx` and `go run` launch. The transport depends on the
// config only - not on the seat - so servers with the same effective config
// share one *mcp.Client per process: this registry keys the instance by the
// config's transport identity, every plugin that references the config
// attaches to it, and the last one to go closes it (so nothing outlives the
// seat that needed it; a seat that never calls an MCP tool never starts
// one). Only the transport is shared: each plugin keeps its own adapter,
// tool names, read-only policy, drift baseline and subscriptions.
//
// Start is lazy for stdio servers. The tool listing of a server that has
// run before is kept in memory and under ~/.ggcode/mcp-listing/<key>.json,
// so a session builds its tools from the listing without spawning; the
// first tool call starts the process (single-flight), handshakes, and
// refreshes the listing. Remote (HTTP/SSE/WS) servers connect at session
// build as before - there is no process to save, and their OAuth prompt
// must appear at startup - only sharing applies to them.

// sharedListing is what a plugin needs from a server to register its tools
// without talking to it: the discovered capabilities plus the instructions.
//
// HandshakeOK is what separates a real listing from a failed start
// (#6399): initialize / tools-list can fail after the transport is up, and
// that failure used to leave an empty listing behind that the next attach
// took for a server with zero tools - every seat then showed "connected,
// 0 tools" for a process that had died at initialize. A listing is kept (in
// memory and in the cache file) only when the handshake succeeded, so a
// zero-tool server is still a connected zero-tool server, while a failed
// one stays failed and is started again.
type sharedListing struct {
	Tools        []mcp.ToolDefinition `json:"tools"`
	Prompts      []string             `json:"prompts,omitempty"`
	Resources    []string             `json:"resources,omitempty"`
	Templates    []string             `json:"templates,omitempty"`
	Instructions string               `json:"instructions,omitempty"`
	HandshakeOK  bool                 `json:"handshake_ok"`
	SavedAt      time.Time            `json:"saved_at"`
}

// usable reports whether a listing may arm a plugin: only one taken from a
// successful handshake. The tool count is not the criterion - a server may
// legitimately list no tools (#4042) - the handshake is.
func (l sharedListing) usable() bool {
	return l.HandshakeOK && !l.SavedAt.IsZero()
}

// sharedServer is one transport instance plus the plugins attached to it.
type sharedServer struct {
	key    string
	cfg    config.MCPServerConfig // the transport template (first attacher's name in its log lines)
	remote bool

	mu       sync.Mutex
	client   *mcp.Client // nil once closed; never a closed client for long (attach replaces it)
	live     bool        // handshake done on the current client
	listing  sharedListing
	starting chan struct{} // non-nil while an explicit start is in flight
	startErr error
	attached map[*MCPPlugin]bool
	owner    *MCPPlugin // whose sampling / elicitation handlers the client carries
}

type sharedRegistry struct {
	mu      sync.Mutex
	servers map[string]*sharedServer
}

// sharedServers is process-wide on purpose: the seats of one Room host are
// the processes' and the whole point is that they share.
var sharedServers = &sharedRegistry{servers: make(map[string]*sharedServer)}

// sharedTransportOf normalizes like mcp.NewClientFromConfig does.
func sharedTransportOf(cfg config.MCPServerConfig) string {
	transport := strings.ToLower(strings.TrimSpace(cfg.Type))
	if transport == "" {
		if cfg.Command == "" && strings.TrimSpace(cfg.URL) != "" {
			transport = "http"
		} else {
			transport = "stdio"
		}
	}
	if transport == "sse" {
		transport = "http"
	}
	return transport
}

// sharedServerKey identifies the transport a config produces: everything the
// process spawn or the remote connection depends on, and nothing that only
// shapes the plugin around it (name, read-only, allow_tool_drift). Remote
// servers keep their name because the OAuth credential store is keyed by
// it: `cf` and `cf2` on one URL are different accounts by design
// (docs/guide/mcp.md, "Multiple Same-URL Servers"). An env entry equal to
// the process env is a no-op for the spawn and left out.
func sharedServerKey(cfg config.MCPServerConfig) string {
	remote := sharedTransportOf(cfg) != "stdio"
	env := make(map[string]string, len(cfg.Env))
	for k, v := range cfg.Env {
		if cur, present := os.LookupEnv(k); !present || cur != v {
			env[k] = v
		}
	}
	identity := struct {
		Transport   string            `json:"transport"`
		Command     string            `json:"command,omitempty"`
		Args        []string          `json:"args,omitempty"`
		Env         map[string]string `json:"env,omitempty"`
		Cwd         string            `json:"cwd,omitempty"`
		URL         string            `json:"url,omitempty"`
		Headers     map[string]string `json:"headers,omitempty"`
		OAuthID     string            `json:"oauth_client_id,omitempty"`
		OAuthSecret string            `json:"oauth_client_secret,omitempty"`
		Stateless   bool              `json:"stateless,omitempty"`
		SkipOSV     bool              `json:"skip_osv_check,omitempty"`
		Name        string            `json:"name,omitempty"`
	}{
		Transport:   sharedTransportOf(cfg),
		Command:     cfg.Command,
		Args:        cfg.Args,
		Env:         env,
		URL:         cfg.URL,
		Headers:     cfg.Headers,
		OAuthID:     cfg.OAuthClientID,
		OAuthSecret: cfg.OAuthClientSecret,
		Stateless:   cfg.Stateless,
		SkipOSV:     cfg.SkipOSVCheck,
	}
	if remote {
		identity.Name = cfg.Name
	}
	// Cwd: the loader never sets cmd.Dir (the process cwd is every seat's),
	// so it is part of the shape only for the day it does; encoding/json
	// writes map keys sorted, so the bytes are canonical.
	encoded, err := json.Marshal(identity)
	if err != nil {
		return fmt.Sprintf("raw:%s|%s|%s", identity.Transport, cfg.Command, cfg.URL)
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])[:24]
}

// sharedAcquire returns the shared instance for cfg, creating the entry on
// first reference. Entries live for the process: a closed entry keeps its
// listing so a later attach needs no start.
func sharedAcquire(cfg config.MCPServerConfig) *sharedServer {
	key := sharedServerKey(cfg)
	sharedServers.mu.Lock()
	defer sharedServers.mu.Unlock()
	if s, ok := sharedServers.servers[key]; ok {
		return s
	}
	s := &sharedServer{
		key:      key,
		cfg:      cfg,
		remote:   sharedTransportOf(cfg) != "stdio",
		attached: make(map[*MCPPlugin]bool),
	}
	sharedServers.servers[key] = s
	return s
}

// listingFor is how a plugin gets a listing to register its tools from.
// eager (user action / reconnect) and remote servers start the transport
// now; a stdio server whose listing is known from an earlier run is armed
// lazily (started=false) and the first tool call starts it; a config that
// never ran starts now, since nothing else knows its tools.
func (s *sharedServer) listingFor(ctx context.Context, eager bool) (listing sharedListing, started bool, err error) {
	if eager || s.remote {
		_, listing, err = s.start(ctx)
		return listing, err == nil, err
	}
	if listing, ok := s.cachedListing(); ok {
		return listing, false, nil
	}
	_, listing, err = s.start(ctx)
	return listing, err == nil, err
}

// currentClient is the instance's client (nil once closed).
func (s *sharedServer) currentClient() *mcp.Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.client
}

// attach adds p to the instance and returns its (lazy-armed) client,
// creating a fresh one when there is none or the old one died.
func (s *sharedServer) attach(p *MCPPlugin) *mcp.Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attached[p] = true
	if s.owner == nil {
		s.owner = p
	}
	if s.client == nil || s.client.IsClosed() {
		s.client = s.newClientLocked()
		s.live = false
	}
	s.installHandlersLocked()
	return s.client
}

// newClientLocked builds the shared client: one notification fan-out for
// every attached plugin, lazy transport, handshake and listing in the hook.
func (s *sharedServer) newClientLocked() *mcp.Client {
	c := mcp.NewClientFromConfig(s.cfg)
	c.SetNotificationHandler(s.dispatchNotification)
	c.EnableLazyStart(
		func(ctx context.Context) error { return s.handshake(ctx, c) },
		func(*mcp.Client) { s.ready(c) },
		func(err error) { s.failed(c, err) },
	)
	return c
}

// installHandlersLocked points the client's server-to-client request handlers
// at the owner plugin's (the first attached): sampling and elicitation are
// answered by one seat's provider / UI per transport, documented in the guide.
func (s *sharedServer) installHandlersLocked() {
	if s.client == nil {
		return
	}
	var sampling mcp.SamplingHandler
	var elicitation mcp.ElicitationHandler
	if s.owner != nil {
		s.owner.mu.RLock()
		sampling, elicitation = s.owner.samplingHandler, s.owner.elicitationHandler
		s.owner.mu.RUnlock()
	}
	s.client.SetSamplingHandler(sampling)
	s.client.SetElicitationHandler(elicitation)
}

// release removes p; the last plugin out closes the transport (Client.Close
// waits for the process). The listing stays for the next attach.
func (s *sharedServer) release(p *MCPPlugin) {
	s.mu.Lock()
	if !s.attached[p] {
		s.mu.Unlock()
		return
	}
	delete(s.attached, p)
	if s.owner == p {
		s.owner = nil
		for q := range s.attached {
			s.owner = q
			break
		}
		s.installHandlersLocked()
	}
	var orphan *mcp.Client
	if len(s.attached) == 0 {
		orphan = s.client
		s.client = nil
		s.live = false
	}
	s.mu.Unlock()
	if orphan != nil {
		debug.Log("mcp-shared", "server=%s: last reference gone, closing shared instance", s.cfg.Name)
		_ = orphan.Close()
	}
}

// start brings the transport up now (single-flight): a concurrent caller
// waits for the in-flight start and shares its result. Returns the client
// and the listing a plugin should build its adapter from.
func (s *sharedServer) start(ctx context.Context) (*mcp.Client, sharedListing, error) {
	s.mu.Lock()
	if s.live && s.client != nil && !s.client.IsClosed() {
		c, l := s.client, s.listing
		s.mu.Unlock()
		return c, l, nil
	}
	if s.starting != nil {
		done := s.starting
		s.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return nil, sharedListing{}, ctx.Err()
		}
		s.mu.Lock()
		c, l, err := s.client, s.listing, s.startErr
		if err != nil {
			c = nil
		}
		s.mu.Unlock()
		return c, l, err
	}
	s.starting = make(chan struct{})
	done := s.starting
	if s.client == nil || s.client.IsClosed() {
		s.client = s.newClientLocked()
		s.live = false
	}
	c := s.client
	s.mu.Unlock()

	err := c.EnsureStarted(ctx)

	s.mu.Lock()
	s.startErr = err
	s.starting = nil
	if err != nil && s.client == c {
		s.client = nil
	}
	c, l := s.client, s.listing
	if err != nil {
		c = nil
	}
	s.mu.Unlock()
	close(done)
	return c, l, err
}

// handshake runs inside the client's lazy single-flight after the transport
// is up: initialize and discover the capabilities (discoverCapabilities does
// the initialize handshake), keep the listing. Exactly one initialize per
// transport - a stateful server rejects a second one.
//
// A failed handshake keeps the previous good listing and writes nothing
// (#6399): the failure is the caller's to report, and an empty listing
// left here would arm the next attach as "connected with 0 tools".
func (s *sharedServer) handshake(ctx context.Context, c *mcp.Client) error {
	tools, prompts, resources, templates, derr := discoverCapabilities(ctx, c)
	s.mu.Lock()
	if s.client == c {
		s.live = derr == nil
	}
	s.mu.Unlock()
	if derr != nil {
		return derr
	}
	listing := sharedListing{
		Tools:        tools,
		Prompts:      prompts,
		Resources:    resources,
		Templates:    templates,
		Instructions: c.Instructions(),
		HandshakeOK:  true,
		SavedAt:      time.Now(),
	}
	s.mu.Lock()
	if s.client == c {
		s.listing = listing
	}
	s.mu.Unlock()
	s.persistListing(listing)
	return nil
}

// ready runs after a successful lazy start (outside every lock): every
// attached plugin adopts the live client and the fresh listing.
func (s *sharedServer) ready(c *mcp.Client) {
	s.mu.Lock()
	if s.client != c {
		s.mu.Unlock()
		return
	}
	l := s.listing
	plugins := s.pluginsLocked()
	s.mu.Unlock()
	for _, p := range plugins {
		p.sharedReady(s, c, l)
	}
}

// failed runs after a failed lazy start: the transport is already torn down
// by the client; drop it so the next attach gets a fresh one, and tell the
// attached plugins so they schedule a recovery like after a crash.
func (s *sharedServer) failed(c *mcp.Client, err error) {
	s.mu.Lock()
	if s.client == c {
		s.client = nil
		s.live = false
	}
	plugins := s.pluginsLocked()
	s.mu.Unlock()
	for _, p := range plugins {
		p.sharedStartFailed(s, c, err)
	}
}

// closeIf closes the shared client when c is still the current one (a crash
// or a reconnect) and tells the other attached plugins their transport is
// gone; a c that was replaced meanwhile is just closed (idempotent).
func (s *sharedServer) closeIf(c *mcp.Client, reason string) {
	if c == nil {
		return
	}
	s.mu.Lock()
	current := s.client == c
	var plugins []*MCPPlugin
	if current {
		s.client = nil
		s.live = false
		plugins = s.pluginsLocked()
	}
	s.mu.Unlock()
	if !current {
		_ = c.Close()
		return
	}
	debug.Log("mcp-shared", "server=%s: closing shared instance (%s)", s.cfg.Name, reason)
	_ = c.Close()
	for _, p := range plugins {
		p.sharedTransportClosed(s, c)
	}
}

// cachedListing returns the listing a plugin can register its tools from
// without a start: the in-memory one, else the on-disk one. Only a listing
// from a successful handshake qualifies (usable), so a server whose last
// start failed is started again instead of being armed from nothing.
func (s *sharedServer) cachedListing() (sharedListing, bool) {
	s.mu.Lock()
	if s.listing.usable() {
		l := s.listing
		s.mu.Unlock()
		return l, true
	}
	s.mu.Unlock()
	l, ok := s.readListingFile()
	if !ok {
		return sharedListing{}, false
	}
	s.mu.Lock()
	if !s.listing.usable() {
		s.listing = l
	}
	l = s.listing
	s.mu.Unlock()
	return l, true
}

func (s *sharedServer) pluginsLocked() []*MCPPlugin {
	out := make([]*MCPPlugin, 0, len(s.attached))
	for p := range s.attached {
		out = append(out, p)
	}
	return out
}

func (s *sharedServer) dispatchNotification(method string, params json.RawMessage) {
	s.mu.Lock()
	plugins := s.pluginsLocked()
	s.mu.Unlock()
	for _, p := range plugins {
		p.handleNotification(method, params)
	}
}

// sharedListingDir is the per-user listing cache. Empty (cache off) without
// a home, or when a test would write under the real one.
func sharedListingDir() string {
	home := config.HomeDir()
	if home == "" {
		return ""
	}
	dir := filepath.Join(home, ".ggcode", "mcp-listing")
	if err := config.GuardRealHomePath(dir, "mcp listing cache"); err != nil {
		return ""
	}
	return dir
}

func (s *sharedServer) listingPath() string {
	dir := sharedListingDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, s.key+".json")
}

// persistListing writes the listing cache file. A listing that did not come
// from a successful handshake is never written (#6399): the file is what a
// later session arms its tools from, and an empty one would make every seat
// show a dead server as connected with no tools.
func (s *sharedServer) persistListing(l sharedListing) {
	if !l.usable() {
		return
	}
	path := s.listingPath()
	if path == "" {
		return
	}
	data, err := json.Marshal(l)
	if err != nil {
		debug.Log("mcp-shared", "server=%s: listing marshal: %v", s.cfg.Name, err)
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		debug.Log("mcp-shared", "server=%s: listing cache dir: %v", s.cfg.Name, err)
		return
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		debug.Log("mcp-shared", "server=%s: listing cache write: %v", s.cfg.Name, err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		debug.Log("mcp-shared", "server=%s: listing cache rename: %v", s.cfg.Name, err)
	}
}

func (s *sharedServer) readListingFile() (sharedListing, bool) {
	path := s.listingPath()
	if path == "" {
		return sharedListing{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return sharedListing{}, false
	}
	var l sharedListing
	// A file without handshake_ok is from a failed start (or a build before
	// the marker existed): not a listing to arm from, start the server.
	if err := json.Unmarshal(data, &l); err != nil || !l.usable() {
		debug.Log("mcp-shared", "server=%s: ignoring listing cache without a successful handshake %s", s.cfg.Name, path)
		return sharedListing{}, false
	}
	return l, true
}
