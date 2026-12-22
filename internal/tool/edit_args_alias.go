package tool

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// The edit tools declare old_text / new_text (snake_case, required) in their
// schemas, but live models frequently send the NESTED edit objects of
// multi_edit_file / multi_file_edit with camelCase oldText / newText, and
// Claude-Code-trained models with Anthropic's old_string / new_string.
// encoding/json silently drops unknown keys, so every such edit decoded to an
// empty old_text and was rejected with "old_text must not be empty" - identical
// on retry, and uncorrectable for the model because nothing named the key.
//
// Two pieces fix this: NormalizeEditKeyAliases copies alias values under the
// canonical names, and editKeysHint names the keys an edit object actually
// carried when old_text is still empty.
//
// The rewrite runs at two layers. The edit tools opt in through the
// ArgumentNormalizer interface, so the agent applies it once when a call is
// admitted (#6195) and everything ahead of Execute - the permission policy, the
// approval preview, ValidateRequiredParams, preflightRequiredCheck,
// computeFileChange - sees the canonical keys; the decoders call it again as
// defense in depth (a call that reaches Execute without passing the agent,
// i.e. any direct Execute caller; code_execution's sandbox cannot reach the
// edit tools today - its tool allowlist is read-only tools plus shell and
// lanchat). The display-only decoders (tui2 approval
// preview, the IM / daemon / chat / ACP formatters) call it on the raw
// arguments they are handed, which may come from the streamed tool call before
// admission.
//
// Precedence rule: a canonical key that is already present always wins (even
// when its value is empty). Alias keys are left in the object so nothing else
// that reads the raw payload (logging, audit, previews) changes behaviour.

// editKeyAliases maps the tolerated alias key names to the canonical ones.
// Keep this list short and observed: camelCase (seen live from glm-5.4 in
// files[].edits[] and edits[]) and Anthropic's old_string/new_string (seen
// from models trained on Claude Code tooling). oldStr / newStr are
// deliberately NOT accepted - never observed in a payload.
var editKeyAliases = map[string]string{
	"oldText":    "old_text",
	"newText":    "new_text",
	"old_string": "old_text",
	"new_string": "new_text",
}

// NormalizeEditKeyAliases returns raw with every JSON object in it rewritten
// so that, for each alias in editKeyAliases whose canonical key is absent,
// the canonical key is added with the alias value. A payload without aliases
// is returned byte-for-byte unchanged (nothing is re-marshalled); malformed
// JSON is returned unchanged so the caller's regular decode reports the error
// exactly as before. Exported for the agent's admission hook (through
// ArgumentNormalizer) and the display-only decoders.
func NormalizeEditKeyAliases(raw json.RawMessage) json.RawMessage {
	if !json.Valid(raw) {
		return raw
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // keep integers exact across the decode/re-marshal round trip
	var root any
	if err := dec.Decode(&root); err != nil {
		return raw
	}
	if !applyEditKeyAliases(root) {
		return raw
	}
	out, err := json.Marshal(root)
	if err != nil {
		return raw
	}
	return out
}

// NormalizeArguments opts EditFile into the agent's admission-time alias
// rewrite (see ArgumentNormalizer).
func (t EditFile) NormalizeArguments(raw json.RawMessage) json.RawMessage {
	return NormalizeEditKeyAliases(raw)
}

// NormalizeArguments opts MultiEditFile into the agent's admission-time alias
// rewrite (see ArgumentNormalizer).
func (t MultiEditFile) NormalizeArguments(raw json.RawMessage) json.RawMessage {
	return NormalizeEditKeyAliases(raw)
}

// NormalizeArguments opts MultiFileEdit into the agent's admission-time alias
// rewrite (see ArgumentNormalizer).
func (t MultiFileEdit) NormalizeArguments(raw json.RawMessage) json.RawMessage {
	return NormalizeEditKeyAliases(raw)
}

// applyEditKeyAliases walks every object and array of the decoded payload
// and reports whether it added at least one canonical key.
func applyEditKeyAliases(node any) bool {
	switch v := node.(type) {
	case map[string]any:
		changed := false
		for _, child := range v {
			if applyEditKeyAliases(child) {
				changed = true
			}
		}
		for alias, canonical := range editKeyAliases {
			if _, ok := v[canonical]; ok {
				continue // canonical key wins
			}
			if val, ok := v[alias]; ok {
				v[canonical] = val
				changed = true
			}
		}
		return changed
	case []any:
		changed := false
		for _, child := range v {
			if applyEditKeyAliases(child) {
				changed = true
			}
		}
		return changed
	}
	return false
}

// editKeysHint is the self-correcting suffix of an "old_text must not be
// empty" error, e.g. " (got keys: newText, oldText; expected old_text/new_text)".
// keys must be the sorted key names the edit object carried in the raw
// payload as the model sent it (before alias normalization); nil means the
// keys are unknown and no suffix is added.
func editKeysHint(keys []string) string {
	if keys == nil {
		return ""
	}
	list := "none"
	if len(keys) > 0 {
		list = strings.Join(keys, ", ")
	}
	return fmt.Sprintf(" (got keys: %s; expected old_text/new_text)", list)
}

// objectKeys returns the sorted key names of a JSON object, nil when raw is
// not an object (null, array, scalar or malformed).
func objectKeys(raw json.RawMessage) []string {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil
	}
	return mapKeys(obj)
}

// mapKeys is sortedKeys with a nil map meaning "no object" (nil result) so
// the caller can tell a null element from an empty {} object.
func mapKeys(m map[string]any) []string {
	if m == nil {
		return nil
	}
	return sortedKeys(m)
}

// editsKeys returns the key names of every element of the top-level "edits"
// array of a multi_edit_file payload, in payload order, for editKeysHint.
// nil when raw cannot be decoded (the main decode reports that instead).
func editsKeys(raw json.RawMessage) [][]string {
	var args struct {
		Edits []map[string]any `json:"edits"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil
	}
	keys := make([][]string, len(args.Edits))
	for i, edit := range args.Edits {
		keys[i] = mapKeys(edit)
	}
	return keys
}

// filesEditsKeys is editsKeys for a multi_file_edit payload: files[i].edits[j].
func filesEditsKeys(raw json.RawMessage) [][][]string {
	var args struct {
		Files []struct {
			Edits []map[string]any `json:"edits"`
		} `json:"files"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil
	}
	keys := make([][][]string, len(args.Files))
	for i, f := range args.Files {
		keys[i] = make([][]string, len(f.Edits))
		for j, edit := range f.Edits {
			keys[i][j] = mapKeys(edit)
		}
	}
	return keys
}

// nth returns s[i], or the zero value when i is out of range, so a key listing
// that could not be decoded drops the hint instead of panicking.
func nth[S ~[]E, E any](s S, i int) E {
	if i < 0 || i >= len(s) {
		var zero E
		return zero
	}
	return s[i]
}
