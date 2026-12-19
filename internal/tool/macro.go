package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/rexcache"
	"github.com/topcheer/ggcode/internal/util"
)

const (
	macroFileName = "macros.json"

	macroMaxSteps = 8

	macroMaxEntries = 50

	macroMaxArgs = 9

	macroStepOutMax  = 2048
	macroTotalOutMax = 16 * 1024
)

var macroNameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{2,40}$`)

type macroStep struct {
	Tool string          `json:"tool"`
	Args json.RawMessage `json:"args"`
}

type macroDef struct {
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	Steps       []macroStep `json:"steps"`
	CreatedAt   time.Time   `json:"created_at"`
	UpdatedAt   time.Time   `json:"updated_at"`
}

type macroStore struct {
	Entries map[string]*macroDef `json:"entries"`
}

type MacroTool struct {
	WorkingDir string
	Registry   *Registry

	mu    sync.Mutex
	cache *macroStore
	// cachePath / cacheRaw identify what the cache was built from: the store
	// file's path and its exact bytes (nil = the file did not exist). The
	// cache used to be loaded once per process and never re-read, so a macro
	// another session defined stayed invisible here until restart, and a
	// WorkingDir change (enter_worktree rebinds it) kept writing to the old
	// tree's .ggcode.
	cachePath string
	cacheRaw  []byte
}

func (t *MacroTool) Name() string { return "macro" }

func (t *MacroTool) Description() string {
	return `Record and replay reusable sequences of read-only tool calls (tool macros).

Actions:
  define {name, description, steps:[{tool, args}]} - persist a macro. steps: 1-8 entries; tool must be a read-only tool; args is a JSON object whose string values may contain {{1}}..{{9}} placeholders substituted at run time. Overwrites an existing macro of the same name.
  run {name, args:[...]} - replay: substitutes args into placeholders, executes each step in order, stops at the first error. Only read-only tools run; write tools can never be part of a macro.
  list - show saved macros (name, description, step count).
  get {name} - show one macro's full definition.
  delete {name} - remove a macro.

Use when the same multi-step read-only pattern recurs across runs (e.g. pre-release checks: git_status + git_log + grep of version files). Persisted to .ggcode/macros.json, shared per workspace.`
}

func (t *MacroTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"action": {
				"type": "string",
				"enum": ["define", "run", "list", "get", "delete"],
				"description": "REQUIRED. Brief activity label shown in the UI in the user's language. Macro operation to perform."
			},
			"name": {
				"type": "string",
				"description": "Macro name (define/run/get/delete). Lowercase letters, digits, hyphen, underscore; 3-41 chars."
			},
			"description": {
				"type": "string",
				"description": "define only. What this macro does, shown in list output."
			},
			"steps": {
				"type": "array",
				"description": "define only. Ordered tool calls: [{tool: 'git_status', args: {path: '.'}}]. Tool must be read-only; 1-8 steps.",
				"items": {
					"type": "object",
					"properties": {
						"tool": {"type": "string"},
						"args": {"type": "object"}
					},
					"required": ["tool"]
				}
			},
			"args": {
				"type": "array",
				"description": "run only. Positional values substituted for {{1}}..{{9}} placeholders, max 9.",
				"items": {"type": ["string", "number", "boolean"]}
			}
		},
		"required": ["action"]
	}`)
}

func (t *MacroTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	var args struct {
		Action      string          `json:"action"`
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Steps       []macroStep     `json:"steps"`
		RunArgs     json.RawMessage `json:"args"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}
	switch args.Action {
	case "define":
		return t.doDefine(args.Name, args.Description, args.Steps)
	case "run":
		return t.doRun(ctx, args.Name, args.RunArgs)
	case "list":
		return t.doList()
	case "get":
		return t.doGet(args.Name)
	case "delete":
		return t.doDelete(args.Name)
	default:
		return Result{IsError: true, Content: fmt.Sprintf("unknown action %q (want define|run|list|get|delete)", args.Action)}, nil
	}
}

func (t *MacroTool) doDefine(name, desc string, steps []macroStep) (Result, error) {
	if !macroNameRe.MatchString(name) {
		return Result{IsError: true, Content: fmt.Sprintf("invalid macro name %q: must match %s", name, macroNameRe.String())}, nil
	}
	if len(steps) == 0 || len(steps) > macroMaxSteps {
		return Result{IsError: true, Content: fmt.Sprintf("steps must be 1..%d, got %d", macroMaxSteps, len(steps))}, nil
	}
	for i, s := range steps {
		if _, ok := readOnlyToolNames[s.Tool]; !ok {
			return Result{IsError: true, Content: fmt.Sprintf("step %d: tool %q is not in the read-only set - macros may only compose read-only tools so write operations keep their normal per-call approval flow", i+1, s.Tool)}, nil
		}
		if len(s.Args) > 0 {
			var probe map[string]any
			if err := json.Unmarshal(s.Args, &probe); err != nil {
				return Result{IsError: true, Content: fmt.Sprintf("step %d: args must be a JSON object: %v", i+1, err)}, nil
			}
		}
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	// Read-modify-write under the store's inter-process lock: two sessions
	// defining different macros at once used to each overwrite the other's
	// entry (last writer wins with a stale copy).
	unlock, err := t.lockStoreLocked()
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("lock macro store: %v", err)}, nil
	}
	defer unlock()
	store, err := t.loadLocked()
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("load macro store: %v", err)}, nil
	}
	if _, exists := store.Entries[name]; !exists && len(store.Entries) >= macroMaxEntries {
		return Result{IsError: true, Content: fmt.Sprintf("macro store full (%d/%d): delete an unused macro first", len(store.Entries), macroMaxEntries)}, nil
	}
	now := time.Now()
	old := store.Entries[name]
	def := &macroDef{Name: name, Description: desc, Steps: steps, UpdatedAt: now}
	if old != nil {
		def.CreatedAt = old.CreatedAt
	} else {
		def.CreatedAt = now
	}
	store.Entries[name] = def
	if err := t.persistLocked(store); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("persist macro store: %v", err)}, nil
	}
	return Result{Content: fmt.Sprintf("macro %q defined: %d step(s)%s", name, len(steps), overwriteNote(old))}, nil
}

func overwriteNote(old *macroDef) string {
	if old == nil {
		return ""
	}
	return " (overwrote previous definition)"
}

func (t *MacroTool) doRun(ctx context.Context, name string, runArgsRaw json.RawMessage) (Result, error) {
	if t.Registry == nil {
		return Result{IsError: true, Content: "tool registry not available"}, nil
	}
	var runArgs []string
	if len(runArgsRaw) > 0 {
		var raw []any
		if err := json.Unmarshal(runArgsRaw, &raw); err != nil {
			return Result{IsError: true, Content: fmt.Sprintf("args must be an array of scalars: %v", err)}, nil
		}
		for _, v := range raw {
			switch v.(type) {
			case string, float64, bool, nil:
				runArgs = append(runArgs, fmt.Sprint(v))
			default:
				return Result{IsError: true, Content: "args must be an array of scalars (string, number, boolean); nested arrays/objects are not supported"}, nil
			}
		}
	}
	if len(runArgs) > macroMaxArgs {
		return Result{IsError: true, Content: fmt.Sprintf("too many args: max %d, got %d", macroMaxArgs, len(runArgs))}, nil
	}

	t.mu.Lock()
	store, err := t.loadLocked()
	var def *macroDef
	if err == nil {
		def = store.Entries[name]
	}
	t.mu.Unlock()
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("load macro store: %v", err)}, nil
	}
	if def == nil {
		return Result{IsError: true, Content: fmt.Sprintf("macro %q not found (action=list to see saved macros)", name)}, nil
	}

	var out strings.Builder
	fmt.Fprintf(&out, "macro %q: %d step(s)\n", name, len(def.Steps))
	total := 0
	for i, s := range def.Steps {

		if _, ok := readOnlyToolNames[s.Tool]; !ok {
			return Result{IsError: true, Content: fmt.Sprintf("%swrite-capable tool %q is not allowed in macro steps (definition failed the execution-time read-only re-check, #4221)\n(stopped at step %d)", fmt.Sprintf("--- step %d/%d %s: ", i+1, len(def.Steps), s.Tool), s.Tool, i+1)}, nil
		}
		expanded, err := expandMacroArgs(s.Args, runArgs)
		if err != nil {
			return Result{IsError: true, Content: fmt.Sprintf("step %d: %v", i+1, err)}, nil
		}
		tool, ok := t.Registry.Get(s.Tool)
		if !ok {
			return Result{IsError: true, Content: fmt.Sprintf("step %d: tool %q not registered", i+1, s.Tool)}, nil
		}
		res, err := tool.Execute(ctx, expanded)
		stepHead := fmt.Sprintf("--- step %d/%d %s: ", i+1, len(def.Steps), s.Tool)
		body := res.Content
		if err != nil {
			return Result{IsError: true, Content: fmt.Sprintf("%serror: %v\n%s(stopped at step %d)", stepHead, err, out.String(), i+1)}, nil
		}
		status := "ok"
		if res.IsError {
			status = "error"
		}
		body = clampRunes(body, macroStepOutMax)
		total += len(stepHead) + len(status) + len(body)
		fmt.Fprintf(&out, "%s%s\n%s\n", stepHead, status, body)
		if total > macroTotalOutMax {
			out.WriteString("... (output budget reached, remaining steps suppressed)\n")
			break
		}
		if res.IsError {
			out.WriteString(fmt.Sprintf("(stopped at step %d: step returned an error)", i+1))
			return Result{IsError: true, Content: out.String()}, nil
		}
	}
	return Result{Content: clampRunes(out.String(), macroTotalOutMax)}, nil
}

func expandMacroArgs(template json.RawMessage, runArgs []string) (json.RawMessage, error) {
	if len(template) == 0 {
		return json.RawMessage("{}"), nil
	}

	placeholderRe := rexcache.Must(`\{\{([1-9])\}\}`)
	out := placeholderRe.ReplaceAllStringFunc(string(template), func(m string) string {

		n := int(m[2] - '0')
		if n <= len(runArgs) {
			esc, err := json.Marshal(runArgs[n-1])
			if err != nil {

				return m
			}
			return strings.Trim(string(esc), `"`)
		}

		return m
	})
	return json.RawMessage(out), nil
}

func (t *MacroTool) doList() (Result, error) {
	t.mu.Lock()
	store, err := t.loadLocked()
	t.mu.Unlock()
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("load macro store: %v", err)}, nil
	}
	if len(store.Entries) == 0 {
		return Result{Content: "no macros saved yet (action=define to create one)"}, nil
	}
	names := make([]string, 0, len(store.Entries))
	for n := range store.Entries {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	fmt.Fprintf(&b, "%d macro(s):\n", len(names))
	for _, n := range names {
		d := store.Entries[n]
		desc := d.Description
		if desc == "" {
			desc = "(no description)"
		}
		fmt.Fprintf(&b, "  %s - %s [%d step(s)]\n", n, desc, len(d.Steps))
	}
	return Result{Content: b.String()}, nil
}

func (t *MacroTool) doGet(name string) (Result, error) {
	t.mu.Lock()
	store, err := t.loadLocked()
	var def *macroDef
	if err == nil {
		def = store.Entries[name]
	}
	t.mu.Unlock()
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("load macro store: %v", err)}, nil
	}
	if def == nil {
		return Result{IsError: true, Content: fmt.Sprintf("macro %q not found", name)}, nil
	}
	data, _ := json.MarshalIndent(def, "", "  ")
	return Result{Content: string(data)}, nil
}

func (t *MacroTool) doDelete(name string) (Result, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	unlock, err := t.lockStoreLocked()
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("lock macro store: %v", err)}, nil
	}
	defer unlock()
	store, err := t.loadLocked()
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("load macro store: %v", err)}, nil
	}
	if _, ok := store.Entries[name]; !ok {
		return Result{IsError: true, Content: fmt.Sprintf("macro %q not found", name)}, nil
	}
	delete(store.Entries, name)
	if err := t.persistLocked(store); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("persist macro store: %v", err)}, nil
	}
	return Result{Content: fmt.Sprintf("macro %q deleted", name)}, nil
}

// storePath is the workspace's macro store. Resolved from the CURRENT
// WorkingDir on every call (not memoized): the agent rebinds a tool's
// WorkingDir after enter_worktree, and a memoized path kept reading and
// writing the previous tree's .ggcode. Callers hold t.mu.
func (t *MacroTool) storePath() string {
	dir := t.WorkingDir
	if dir == "" {
		dir, _ = os.Getwd()
	}
	return filepath.Join(dir, ".ggcode", macroFileName)
}

// lockStoreLocked takes the inter-process lock for the store file so a
// define/delete read-modify-write does not race another session's. The lock
// file sits next to the store; it is never removed (removing a flock'ed file
// opens the classic unlink race). Callers hold t.mu.
func (t *MacroTool) lockStoreLocked() (func(), error) {
	path := t.storePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	return util.FileLock(path + ".lock")
}

// loadLocked returns the store for the current WorkingDir, re-reading the
// file whenever its bytes differ from what the cache was built from (the
// store is a few KB at most, so the comparison is one small read). A macro
// defined by another session therefore shows up on the next list/run here.
// Callers hold t.mu.
func (t *MacroTool) loadLocked() (*macroStore, error) {
	path := t.storePath()
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if os.IsNotExist(err) {
		data = nil
	}
	if t.cache != nil && t.cachePath == path && bytes.Equal(t.cacheRaw, data) {
		return t.cache, nil
	}
	t.cache, t.cachePath, t.cacheRaw = nil, "", nil
	store := &macroStore{Entries: map[string]*macroDef{}}
	if data != nil {
		if err := json.Unmarshal(data, store); err != nil {
			// Fail open like knowledge_graph / goal_graph: quarantine the
			// damaged file with a timestamp so a second corruption never
			// overwrites the first copy, then start from an empty store.
			_ = quarantineCorruptStore(path)
			t.cache, t.cachePath, t.cacheRaw = store, path, nil
			return t.cache, nil
		}
		if store.Entries == nil {
			store.Entries = map[string]*macroDef{}
		}
	}
	t.cache, t.cachePath, t.cacheRaw = store, path, data
	return t.cache, nil
}

// persistLocked writes the store atomically (temp file + rename) so a reader
// in another session never sees a half-written file, and a crash mid-write
// leaves the previous store intact. Callers hold t.mu.
func (t *MacroTool) persistLocked(store *macroStore) error {
	path := t.storePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".macros-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	t.cache, t.cachePath, t.cacheRaw = store, path, data
	return nil
}

func clampRunes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "\n... (truncated)"
}
