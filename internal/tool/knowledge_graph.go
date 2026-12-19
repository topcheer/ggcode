package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/topcheer/ggcode/internal/util"
)

const (
	kgMaxTitle      = 200
	kgMaxContent    = 4000
	kgMaxTags       = 8
	kgMaxNodes      = 500
	kgMaxEdges      = 1000
	kgFileName      = "knowledge-graph.json"
	kgQueryResults  = 30
	kgTraceMaxDepth = 5
	kgTraceMaxNodes = 50
)

var kgNodeTypes = map[string]bool{
	"decision": true, "pattern": true, "entity": true, "issue": true, "note": true,
}

var kgEdgeTypes = map[string]bool{
	"depends-on": true, "supersedes": true, "relates-to": true,
	"implements": true, "contradicts": true, "evolves-from": true,
}

type kgNode struct {
	ID        string    `json:"id"`
	Type      string    `json:"type"`
	Title     string    `json:"title"`
	Content   string    `json:"content,omitempty"`
	Tags      []string  `json:"tags,omitempty"`
	Status    string    `json:"status,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type kgEdge struct {
	From       string     `json:"from"`
	To         string     `json:"to"`
	Type       string     `json:"type"`
	RecordedAt time.Time  `json:"recorded_at,omitempty"`
	ValidFrom  *time.Time `json:"valid_from,omitempty"`
	ValidUntil *time.Time `json:"valid_until,omitempty"`
}

type kgStore struct {
	Nodes map[string]*kgNode `json:"nodes"`
	Edges []kgEdge           `json:"edges"`
	// Tombstones persists node deletions (id -> deletion time) so OTHER
	// instances sharing the file honor them too: a stale instance's
	// save-time disk merge must not resurrect a node another instance
	// deleted. A node re-created later (UpdatedAt after the deletion) is a
	// new fact and survives. omitempty keeps the on-disk format unchanged
	// for stores that never deleted anything.
	Tombstones map[string]time.Time `json:"tombstones,omitempty"`
}

type kgParams struct {
	Action    string   `json:"action"`
	ID        string   `json:"id"`
	Type      string   `json:"type"`
	Title     string   `json:"title"`
	Content   string   `json:"content"`
	Tags      []string `json:"tags"`
	Status    string   `json:"status"`
	To        string   `json:"to"`
	Query     string   `json:"query"`
	ValidFrom string   `json:"valid_from"`
	AsOf      string   `json:"as_of"`
}

type KnowledgeGraphTool struct {
	WorkingDir string

	mu       sync.Mutex
	filePath string
	cache    *kgStore
	loaded   bool
	// tombstones records the nodes this instance deleted (id -> deletion
	// time). save() merges the on-disk store back in to keep other instances'
	// concurrent additions, which resurrected deleted nodes; applyTombstones
	// drops them again after that merge. A node re-created later by another
	// instance (UpdatedAt after the deletion) survives.
	tombstones map[string]time.Time
}

func (t *KnowledgeGraphTool) Name() string { return "knowledge_graph" }

func (t *KnowledgeGraphTool) Description() string {
	return `Manage a persistent knowledge graph for the codebase. Records structured facts (decisions, patterns, entities, issues) and their relationships (depends-on, supersedes, relates-to) that accumulate across sessions. Different from save_memory: this is structured domain knowledge about the codebase, not behavioral rules for the agent. Edges carry bi-temporal validity: invalidate marks a fact as no-longer-true while history stays queryable via trace as_of=<RFC3339>. Actions: add, link, invalidate, query, list, delete, trace, stats.`
}

func (t *KnowledgeGraphTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"action": {"type": "string", "enum": ["add", "link", "invalidate", "query", "list", "delete", "trace", "stats"], "description": "Action to perform"},
			"id": {"type": "string", "description": "Node ID (for delete, trace, link). Auto-generated from title if omitted on add."},
			"type": {"type": "string", "description": "Node type (add) or edge type (link). Nodes: decision, pattern, entity, issue, note. Edges: depends-on, supersedes, relates-to, implements, contradicts, evolves-from"},
			"title": {"type": "string", "description": "Node title (add, query)"},
			"content": {"type": "string", "description": "Node content/detail (add)"},
			"tags": {"type": "array", "items": {"type": "string"}, "description": "Tags for categorization (add, query filter)"},
			"status": {"type": "string", "description": "Lifecycle status for decisions: proposed, accepted, superseded, rejected (add)"},
			"to": {"type": "string", "description": "Target node ID (link)"},
			"query": {"type": "string", "description": "Search text matching title/content/tags (query)"},
			"valid_from": {"type": "string", "description": "RFC3339 fact-validity start (link, optional; defaults to now). A fact whose prior interval was invalidated may be re-asserted."},
			"as_of": {"type": "string", "description": "RFC3339 point-in-time view (trace): only edges whose validity interval covers as_of are traversed"}
		},
		"required": ["action"]
	}`)
}

func (t *KnowledgeGraphTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	var p kgParams
	if err := json.Unmarshal(input, &p); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	store, err := t.load()
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("failed to load knowledge graph: %v", err)}, nil
	}

	switch p.Action {
	case "add":
		return t.doAdd(store, &p)
	case "link":
		return t.doLink(store, &p)
	case "invalidate":
		return t.doInvalidate(store, &p)
	case "query":
		return t.doQuery(store, &p)
	case "list":
		return t.doList(store)
	case "delete":
		return t.doDelete(store, &p)
	case "trace":
		return t.doTrace(store, &p)
	case "stats":
		return t.doStats(store)
	default:
		return Result{IsError: true, Content: fmt.Sprintf("unknown action %q", p.Action)}, nil
	}
}

func (t *KnowledgeGraphTool) doAdd(s *kgStore, p *kgParams) (Result, error) {
	if p.Title == "" {
		return Result{IsError: true, Content: "title is required for add"}, nil
	}
	if len(p.Title) > kgMaxTitle {
		return Result{IsError: true, Content: fmt.Sprintf("title too long (max %d)", kgMaxTitle)}, nil
	}
	if len(p.Content) > kgMaxContent {
		return Result{IsError: true, Content: fmt.Sprintf("content too long (max %d)", kgMaxContent)}, nil
	}
	nt := p.Type
	if nt == "" {
		nt = "note"
	}
	if !kgNodeTypes[nt] {
		return Result{IsError: true, Content: fmt.Sprintf("invalid node type %q", nt)}, nil
	}
	if len(p.Tags) > kgMaxTags {
		return Result{IsError: true, Content: fmt.Sprintf("too many tags (max %d)", kgMaxTags)}, nil
	}
	if len(s.Nodes) >= kgMaxNodes {
		return Result{IsError: true, Content: fmt.Sprintf("graph full (%d/%d nodes)", len(s.Nodes), kgMaxNodes)}, nil
	}

	id := p.ID
	idWasAuto := false
	if id == "" {
		id = slugify(p.Title)
		idWasAuto = true
	}
	if len(id) > 80 {

		id = truncateIDBytes(id, 80)
	}

	if idWasAuto {
		for i := 2; ; i++ {
			ex, exists := s.Nodes[id]
			if !exists || strings.EqualFold(ex.Title, p.Title) {
				break
			}
			suffix := fmt.Sprintf("-%d", i)
			base := id
			if len(base)+len(suffix) > 80 {
				base = truncateIDBytes(base, 80-len(suffix))
			}
			id = base + suffix
		}
	}

	now := time.Now()
	delete(t.tombstones, id) // explicit re-add of a deleted id clears its tombstone
	delete(s.Tombstones, id)

	prevTitle := ""
	if ex, ok := s.Nodes[id]; ok {
		prevTitle = ex.Title

		if p.Type != "" {
			ex.Type = nt
		}
		if p.Title != "" {
			ex.Title = p.Title
		}

		if p.Content != "" {
			ex.Content = p.Content
		}
		if p.Tags != nil {
			ex.Tags = p.Tags
		}
		if p.Status != "" {
			ex.Status = p.Status
		}
		ex.UpdatedAt = now
	} else {
		s.Nodes[id] = &kgNode{ID: id, Type: nt, Title: p.Title, Content: p.Content, Tags: p.Tags, Status: p.Status, CreatedAt: now, UpdatedAt: now}
	}

	if err := t.save(s); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("failed to save: %v", err)}, nil
	}

	note := ""
	if prevTitle != "" && p.Title != "" && !strings.EqualFold(prevTitle, p.Title) {
		note = fmt.Sprintf(" (note: slug '%s' already existed with title %q - fields were overwritten)", id, prevTitle)
	}
	return Result{Content: fmt.Sprintf("Node '%s' (%s) saved%s. Total: %d nodes.", id, nt, note, len(s.Nodes))}, nil
}

func (t *KnowledgeGraphTool) doLink(s *kgStore, p *kgParams) (Result, error) {
	if p.ID == "" || p.To == "" {
		return Result{IsError: true, Content: "both id (source) and to (target) required"}, nil
	}
	if !kgEdgeTypes[p.Type] {
		return Result{IsError: true, Content: fmt.Sprintf("invalid edge type %q", p.Type)}, nil
	}
	if _, ok := s.Nodes[p.ID]; !ok {
		return Result{IsError: true, Content: fmt.Sprintf("source %q not found", p.ID)}, nil
	}
	if _, ok := s.Nodes[p.To]; !ok {
		return Result{IsError: true, Content: fmt.Sprintf("target %q not found", p.To)}, nil
	}
	now := time.Now()
	var vf *time.Time
	if p.ValidFrom != "" && !strings.EqualFold(strings.TrimSpace(p.ValidFrom), "now") {
		tm, err := kgParseTime(p.ValidFrom)
		if err != nil {
			return Result{IsError: true, Content: fmt.Sprintf("invalid valid_from: %v", err)}, nil
		}
		vf = &tm
	}

	relink := false
	newFrom := defaultValidFrom(vf, now)
	for _, e := range s.Edges {
		if e.From == p.ID && e.To == p.To && e.Type == p.Type {
			if kgEdgeValidAt(&e, now) {
				return Result{Content: fmt.Sprintf("Edge %s --[%s]--> %s already exists.", p.ID, p.Type, p.To)}, nil
			}
			if e.ValidUntil == nil {

				from := "the beginning"
				if e.ValidFrom != nil {
					from = e.ValidFrom.Format(time.RFC3339)
				}
				return Result{Content: fmt.Sprintf("Edge %s --[%s]--> %s already exists (valid from %s).",
					p.ID, p.Type, p.To, from)}, nil
			}

			if e.ValidFrom != nil && newFrom.Before(*e.ValidUntil) {
				return Result{Content: fmt.Sprintf(
					"Edge %s --[%s]--> %s overlaps its prior interval [%s, %s); re-assert with valid_from >= %s.",
					p.ID, p.Type, p.To, e.ValidFrom.Format(time.RFC3339), e.ValidUntil.Format(time.RFC3339), e.ValidUntil.Format(time.RFC3339))}, nil
			}
			relink = true
		}
	}
	if len(s.Edges) >= kgMaxEdges {
		return Result{IsError: true, Content: fmt.Sprintf("edge limit (%d)", kgMaxEdges)}, nil
	}
	s.Edges = append(s.Edges, kgEdge{From: p.ID, To: p.To, Type: p.Type, RecordedAt: now, ValidFrom: newFrom})
	if err := t.save(s); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("failed to save: %v", err)}, nil
	}
	prefix := ""
	if relink {
		prefix = "Re-validated (prior interval invalidated). "
	}
	return Result{Content: fmt.Sprintf("Linked: %s --[%s]--> %s. %sTotal edges: %d.", p.ID, p.Type, p.To, prefix, len(s.Edges))}, nil
}

func (t *KnowledgeGraphTool) doInvalidate(s *kgStore, p *kgParams) (Result, error) {
	if p.ID == "" || p.To == "" {
		return Result{IsError: true, Content: "both id (source) and to (target) required"}, nil
	}
	if p.Type != "" && !kgEdgeTypes[p.Type] {
		return Result{IsError: true, Content: fmt.Sprintf("invalid edge type %q", p.Type)}, nil
	}
	now := time.Now()
	n := 0
	for i := range s.Edges {
		e := &s.Edges[i]
		if e.From != p.ID || e.To != p.To {
			continue
		}
		if p.Type != "" && e.Type != p.Type {
			continue
		}
		if !kgEdgeValidAt(e, now) {
			continue
		}
		until := now
		e.ValidUntil = &until
		n++
	}
	if n == 0 {
		return Result{Content: fmt.Sprintf("No currently-valid edge %s --> %s found.", p.ID, p.To)}, nil
	}
	if err := t.save(s); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("failed to save: %v", err)}, nil
	}
	return Result{Content: fmt.Sprintf("Invalidated %d edge(s) %s --> %s (valid until %s). Historical view: trace with as_of. Total edges: %d.", n, p.ID, p.To, now.Format(time.RFC3339), len(s.Edges))}, nil
}

func (t *KnowledgeGraphTool) doQuery(s *kgStore, p *kgParams) (Result, error) {
	q := strings.ToLower(p.Query)
	var matches []*kgNode
	for _, n := range s.Nodes {
		if p.Type != "" && n.Type != p.Type {
			continue
		}

		if len(p.Tags) > 0 {
			nodeTags := make(map[string]bool, len(n.Tags))
			for _, t := range n.Tags {
				nodeTags[strings.ToLower(t)] = true
			}
			ok := true
			for _, want := range p.Tags {
				if !nodeTags[strings.ToLower(want)] {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
		}
		if q == "" {
			matches = append(matches, n)
		} else {
			hay := strings.ToLower(n.Title + " " + n.Content + " " + strings.Join(n.Tags, " "))
			if strings.Contains(hay, q) {
				matches = append(matches, n)
			}
		}
	}
	if len(matches) == 0 {
		return Result{Content: "No matching nodes found."}, nil
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].UpdatedAt.After(matches[j].UpdatedAt) })
	if len(matches) > kgQueryResults {
		matches = matches[:kgQueryResults]
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Found %d node(s):\n\n", len(matches)))
	for _, n := range matches {
		formatNodeShort(&sb, n)
	}
	return Result{Content: sb.String()}, nil
}

func (t *KnowledgeGraphTool) doList(s *kgStore) (Result, error) {
	if len(s.Nodes) == 0 {
		return Result{Content: "Knowledge graph is empty. Use action='add' to create your first node."}, nil
	}
	byType := make(map[string][]*kgNode)
	for _, n := range s.Nodes {
		byType[n.Type] = append(byType[n.Type], n)
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Knowledge Graph: %d nodes, %d edges\n\n", len(s.Nodes), len(s.Edges)))
	for _, typ := range []string{"decision", "pattern", "entity", "issue", "note"} {
		nodes := byType[typ]
		if len(nodes) == 0 {
			continue
		}
		sort.Slice(nodes, func(i, j int) bool { return nodes[i].UpdatedAt.After(nodes[j].UpdatedAt) })
		sb.WriteString(fmt.Sprintf("[%s] (%d)\n", typ, len(nodes)))
		for _, n := range nodes {
			st := ""
			if n.Status != "" {
				st = fmt.Sprintf(" (%s)", n.Status)
			}
			sb.WriteString(fmt.Sprintf("  - %s%s: %s\n", n.ID, st, n.Title))
		}
		sb.WriteString("\n")
	}
	return Result{Content: sb.String()}, nil
}

func (t *KnowledgeGraphTool) doDelete(s *kgStore, p *kgParams) (Result, error) {
	if p.ID == "" {
		return Result{IsError: true, Content: "id is required for delete"}, nil
	}
	if _, ok := s.Nodes[p.ID]; !ok {
		return Result{IsError: true, Content: fmt.Sprintf("node %q not found", p.ID)}, nil
	}
	delete(s.Nodes, p.ID)
	if t.tombstones == nil {
		t.tombstones = make(map[string]time.Time)
	}
	at := time.Now()
	t.tombstones[p.ID] = at
	// Persist the tombstone: another instance holding a pre-delete cache
	// must drop the node on its next save instead of resurrecting it.
	if s.Tombstones == nil {
		s.Tombstones = make(map[string]time.Time)
	}
	s.Tombstones[p.ID] = at
	newEdges := s.Edges[:0]
	rm := 0
	for _, edge := range s.Edges {
		if edge.From == p.ID || edge.To == p.ID {
			rm++
			continue
		}
		newEdges = append(newEdges, edge)
	}
	s.Edges = newEdges
	if err := t.save(s); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("failed to save: %v", err)}, nil
	}
	return Result{Content: fmt.Sprintf("Deleted '%s' + %d edges. Remaining: %d nodes, %d edges.", p.ID, rm, len(s.Nodes), len(s.Edges))}, nil
}

func (t *KnowledgeGraphTool) doTrace(s *kgStore, p *kgParams) (Result, error) {
	if p.ID == "" {
		return Result{IsError: true, Content: "id is required for trace"}, nil
	}
	if _, ok := s.Nodes[p.ID]; !ok {
		return Result{IsError: true, Content: fmt.Sprintf("node %q not found", p.ID)}, nil
	}
	var asOf time.Time
	asOfSet := false
	if p.AsOf != "" {
		tm, err := kgParseTime(p.AsOf)
		if err != nil {
			return Result{IsError: true, Content: fmt.Sprintf("invalid as_of: %v", err)}, nil
		}
		asOf = tm
		asOfSet = true
	}
	now := time.Now()
	hidden := 0

	visited := map[string]bool{p.ID + "\x00": true}
	type fi struct {
		id    string
		depth int
	}
	queue := []fi{{p.ID, 0}}
	var lines []string
	count := 0
	for len(queue) > 0 && count < kgTraceMaxNodes {
		item := queue[0]
		queue = queue[1:]
		node := s.Nodes[item.id]
		if node == nil {
			continue
		}
		if item.depth == 0 {
			lines = append(lines, fmt.Sprintf("[%s] %s", node.Type, node.Title))
		}
		if item.depth >= kgTraceMaxDepth {
			continue
		}
		at := now
		if asOfSet {
			at = asOf
		}
		for _, e := range s.Edges {

			vkey := e.From + "\x00" + e.To + "\x00" + e.Type
			if e.From != item.id || visited[vkey] {
				continue
			}
			if !kgEdgeValidAt(&e, at) {
				hidden++
				continue
			}
			visited[vkey] = true
			tgt := s.Nodes[e.To]
			if tgt == nil {
				continue
			}
			ind := strings.Repeat("  ", item.depth+1)
			lines = append(lines, fmt.Sprintf("%s--[%s]--> [%s] %s", ind, e.Type, tgt.Type, tgt.Title))
			queue = append(queue, fi{e.To, item.depth + 1})
			count++
		}
	}
	if len(lines) <= 1 {
		msg := fmt.Sprintf("Node '%s' has no outgoing relationships.", p.ID)
		if hidden > 0 {
			msg = fmt.Sprintf("Node '%s' has no outgoing relationships within the validity window (%d edge(s) hidden; pass as_of=<RFC3339> for a historical view).", p.ID, hidden)
		}
		return Result{Content: msg}, nil
	}
	if hidden > 0 {
		lines = append(lines, fmt.Sprintf("(%d edge(s) outside the validity window hidden; pass as_of=<RFC3339> for a historical view)", hidden))
	}
	return Result{Content: fmt.Sprintf("Trace from '%s':\n%s", p.ID, strings.Join(lines, "\n"))}, nil
}

func (t *KnowledgeGraphTool) doStats(s *kgStore) (Result, error) {
	bt := map[string]int{}
	bs := map[string]int{}
	for _, n := range s.Nodes {
		bt[n.Type]++
		if n.Status != "" {
			bs[n.Status]++
		}
	}
	be := map[string]int{}
	now := time.Now()
	current, invalidated := 0, 0
	for _, e := range s.Edges {
		be[e.Type]++
		if kgEdgeValidAt(&e, now) {
			current++
		} else {
			invalidated++
		}
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Knowledge Graph: %d/%d nodes, %d/%d edges\n", len(s.Nodes), kgMaxNodes, len(s.Edges), kgMaxEdges))
	for _, typ := range []string{"decision", "pattern", "entity", "issue", "note"} {
		if bt[typ] > 0 {
			sb.WriteString(fmt.Sprintf("  %s: %d\n", typ, bt[typ]))
		}
	}
	if len(bs) > 0 {
		sb.WriteString("Statuses:\n")
		for _, st := range []string{"proposed", "accepted", "superseded", "rejected"} {
			if bs[st] > 0 {
				sb.WriteString(fmt.Sprintf("  %s: %d\n", st, bs[st]))
			}
		}
	}
	if len(be) > 0 {
		sb.WriteString("Edges:\n")
		for _, et := range []string{"depends-on", "supersedes", "relates-to", "implements", "contradicts", "evolves-from"} {
			if be[et] > 0 {
				sb.WriteString(fmt.Sprintf("  %s: %d\n", et, be[et]))
			}
		}
		sb.WriteString(fmt.Sprintf("  edge validity: %d current, %d invalidated\n", current, invalidated))
	}
	return Result{Content: sb.String()}, nil
}

func defaultValidFrom(vf *time.Time, now time.Time) *time.Time {
	if vf != nil {
		return vf
	}
	return &now
}

func (t *KnowledgeGraphTool) Clone() Tool {
	return &KnowledgeGraphTool{WorkingDir: t.WorkingDir}
}

func (t *KnowledgeGraphTool) kgPath() string {
	if t.filePath != "" {
		return t.filePath
	}
	t.filePath = filepath.Join(t.WorkingDir, ".ggcode", kgFileName)
	return t.filePath
}

func (t *KnowledgeGraphTool) load() (*kgStore, error) {
	if t.loaded {
		return t.cache, nil
	}
	data, err := os.ReadFile(t.kgPath())
	if err != nil {
		if os.IsNotExist(err) {
			t.cache = &kgStore{Nodes: make(map[string]*kgNode), Edges: []kgEdge{}}
			t.loaded = true
			return t.cache, nil
		}
		return nil, err
	}
	var s kgStore
	if err := json.Unmarshal(data, &s); err != nil {
		// Start from an empty graph rather than failing every call until the
		// file is removed by hand; the unreadable file is kept beside it.
		if rerr := quarantineCorruptStore(t.kgPath()); rerr != nil {
			return nil, fmt.Errorf("corrupt knowledge graph: %v (cannot move it aside: %w)", err, rerr)
		}
		t.cache = &kgStore{Nodes: make(map[string]*kgNode), Edges: []kgEdge{}}
		t.loaded = true
		return t.cache, nil
	}
	if s.Nodes == nil {
		s.Nodes = make(map[string]*kgNode)
	}
	if s.Edges == nil {
		s.Edges = []kgEdge{}
	}
	t.cache = &s
	t.loaded = true
	t.absorbTombstones(s.Tombstones)
	return t.cache, nil
}

func (t *KnowledgeGraphTool) save(s *kgStore) error {
	dir := filepath.Dir(t.kgPath())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	// The read-merge-write below must be one atomic step against other
	// instances sharing this file (a Clone() sub-agent, another seat). Two
	// unsynchronized saves could both read the old disk state before either
	// rename landed, and the second write silently dropped the first one's
	// nodes/edges - or raced on the shared .tmp name. The lock is held
	// through the rename; a crashed holder releases it with its process.
	unlock, err := util.FileLock(t.kgPath() + ".lock")
	if err != nil {
		return fmt.Errorf("lock knowledge graph: %w", err)
	}
	defer unlock()

	disk, derr := t.readDiskFresh()
	if derr != nil {
		return derr
	}
	if disk != nil {
		// Deletions recorded by other instances apply to this save too.
		t.absorbTombstones(disk.Tombstones)
		if len(t.tombstones) > 0 {
			if s.Tombstones == nil {
				s.Tombstones = make(map[string]time.Time, len(t.tombstones))
			}
			for id, at := range t.tombstones {
				if prev, ok := s.Tombstones[id]; !ok || at.After(prev) {
					s.Tombstones[id] = at
				}
			}
		}
		s = t.applyTombstones(mergeKGStores(disk, s))
		// A tombstone whose node survived (re-created after the deletion)
		// is spent: drop it so it is not carried in the file forever.
		for id := range s.Tombstones {
			if _, ok := s.Nodes[id]; ok {
				delete(s.Tombstones, id)
				delete(t.tombstones, id)
			}
		}
		t.cache = s
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	// Per-writer temp name: an older instance (pre-lock) or an external
	// process may still write the shared .tmp path.
	tmp := fmt.Sprintf("%s.%d.tmp", t.kgPath(), os.Getpid())
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	t.cache = s
	return os.Rename(tmp, t.kgPath())
}

// readDiskFresh returns the store as it is on disk right now for the
// read-merge-write in save, or nil when there is nothing to merge (no file,
// or an unreadable one that was moved aside). A file that became unreadable
// since load() is quarantined rather than overwritten by the save.
func (t *KnowledgeGraphTool) readDiskFresh() (*kgStore, error) {
	data, err := os.ReadFile(t.kgPath())
	if err != nil {
		return nil, nil
	}
	var s kgStore
	if err := json.Unmarshal(data, &s); err != nil {
		if rerr := quarantineCorruptStore(t.kgPath()); rerr != nil {
			return nil, fmt.Errorf("corrupt knowledge graph on disk: %v (cannot move it aside: %w)", err, rerr)
		}
		return nil, nil
	}
	if s.Nodes == nil {
		s.Nodes = make(map[string]*kgNode)
	}
	if s.Edges == nil {
		s.Edges = []kgEdge{}
	}
	return &s, nil
}

// absorbTombstones merges on-disk tombstones into this instance's set: a
// deletion made by another instance applies here as well.
func (t *KnowledgeGraphTool) absorbTombstones(disk map[string]time.Time) {
	for id, at := range disk {
		if t.tombstones == nil {
			t.tombstones = make(map[string]time.Time)
		}
		if prev, ok := t.tombstones[id]; !ok || at.After(prev) {
			t.tombstones[id] = at
		}
	}
}

func mergeKGStores(disk, mem *kgStore) *kgStore {
	for id, dn := range disk.Nodes {
		mn, ok := mem.Nodes[id]
		if !ok {
			mem.Nodes[id] = dn
			continue
		}
		// Same id on both sides: keep the newer write. A stale instance
		// must not revert another instance's later update; ties keep the
		// in-memory copy, the one this instance just edited.
		if dn.UpdatedAt.After(mn.UpdatedAt) {
			mem.Nodes[id] = dn
		}
	}
	idx := make(map[string]int, len(mem.Edges))
	for i, e := range mem.Edges {
		idx[kgEdgeID(e)] = i
	}
	for _, e := range disk.Edges {
		k := kgEdgeID(e)
		if i, ok := idx[k]; ok {
			memE := mem.Edges[i]
			// An invalidation (ValidUntil set) made by another instance
			// after this one loaded must survive.
			if e.ValidUntil != nil && (memE.ValidUntil == nil || memE.ValidUntil.Before(*e.ValidUntil)) {
				mem.Edges[i] = e
			}
			continue
		}
		idx[k] = len(mem.Edges)
		mem.Edges = append(mem.Edges, e)
	}
	return mem
}

// kgEdgeID identifies one validity interval of an edge. The triple
// (from, to, type) is NOT unique: a re-link after invalidate records a
// second interval of the same edge at a later RecordedAt. ValidUntil is
// mutable (invalidate) and therefore not part of the identity.
func kgEdgeID(e kgEdge) string {
	return strings.Join([]string{e.From, e.To, e.Type, e.RecordedAt.Format(time.RFC3339Nano)}, "\x00")
}

// applyTombstones removes the nodes this instance deleted (and edges touching
// them) from a store that mergeKGStores just topped up from disk. Only the
// pre-deletion version is dropped: a node whose UpdatedAt is after the
// deletion (re-created by another instance) and edges recorded after it stay.
func (t *KnowledgeGraphTool) applyTombstones(s *kgStore) *kgStore {
	if len(t.tombstones) == 0 {
		return s
	}
	for id, at := range t.tombstones {
		if n, ok := s.Nodes[id]; ok && !n.UpdatedAt.After(at) {
			delete(s.Nodes, id)
		}
	}
	kept := s.Edges[:0]
	for _, e := range s.Edges {
		if t.edgePredatesTombstone(e.From, e.RecordedAt) || t.edgePredatesTombstone(e.To, e.RecordedAt) {
			continue
		}
		kept = append(kept, e)
	}
	s.Edges = kept
	return s
}

func (t *KnowledgeGraphTool) edgePredatesTombstone(nodeID string, recorded time.Time) bool {
	at, gone := t.tombstones[nodeID]
	return gone && !recorded.After(at)
}

func kgParseTime(s string) (time.Time, error) {
	if strings.EqualFold(strings.TrimSpace(s), "now") {
		return time.Now(), nil
	}
	tm, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
	if err != nil {
		return time.Time{}, fmt.Errorf("want RFC3339 (e.g. 2026-01-02T15:04:05Z), got %q", s)
	}
	return tm, nil
}

func truncateIDBytes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	if cut == 0 {
		return s[:n]
	}
	return s[:cut]
}

func kgEdgeValidAt(e *kgEdge, at time.Time) bool {
	if e.ValidFrom != nil && at.Before(*e.ValidFrom) {
		return false
	}
	if e.ValidUntil != nil && !at.Before(*e.ValidUntil) {
		return false
	}
	return true
}

func slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, r := range []string{" ", "_", "/"} {
		s = strings.ReplaceAll(s, r, "-")
	}
	for strings.Contains(s, "--") {
		s = strings.ReplaceAll(s, "--", "-")
	}
	var sb strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			sb.WriteRune(r)
		}
	}
	res := strings.Trim(sb.String(), "-")
	if res == "" {
		res = fmt.Sprintf("node-%d", time.Now().UnixNano()%100000)
	}
	return res
}

func formatNodeShort(sb *strings.Builder, n *kgNode) {
	sb.WriteString(fmt.Sprintf("[%s] %s (id=%s)\n", n.Type, n.Title, n.ID))
	if n.Content != "" {
		pv := n.Content

		if utf8.RuneCountInString(pv) > 200 {
			pv = string([]rune(pv)[:200]) + "..."
		}
		sb.WriteString(fmt.Sprintf("  %s\n", pv))
	}
	if len(n.Tags) > 0 {
		sb.WriteString(fmt.Sprintf("  tags: %s\n", strings.Join(n.Tags, ", ")))
	}
}
