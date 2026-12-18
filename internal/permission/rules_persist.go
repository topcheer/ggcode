package permission

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/util"
)

type PermissionRulesFile struct {
	ToolOverrides        map[string]string `json:"tool_overrides"`
	CommandAllowPatterns []string          `json:"command_allow_patterns"`
	CommandDenyPatterns  []string          `json:"command_deny_patterns"`
}

func RulesFilePath(configDir string) string {
	return filepath.Join(configDir, "permission_rules.json")
}

func emptyRules() *PermissionRulesFile {
	return &PermissionRulesFile{
		ToolOverrides:        make(map[string]string),
		CommandAllowPatterns: []string{},
		CommandDenyPatterns:  []string{},
	}
}

// LoadRules reads the persisted rules file. A missing file means "no rules
// yet". Callers that must not silently degrade a corrupt file to "no rules"
// (which drops deny/ask pins and lets bypass mode allow what the user had
// forbidden) should use LoadRulesStrict and fail closed on error.
func LoadRules(path string) *PermissionRulesFile {
	data, _ := LoadRulesStrict(path)
	return data
}

// LoadRulesStrict is LoadRules with corruption made visible: it returns empty
// rules AND a non-nil error when the file exists but cannot be read or parsed.
func LoadRulesStrict(path string) (*PermissionRulesFile, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return emptyRules(), nil
		}
		debug.Log("permission", "rules file %s is unreadable, refusing to treat it as empty: %v", path, err)
		return emptyRules(), fmt.Errorf("read rules file %s: %w", path, err)
	}
	var data PermissionRulesFile
	if err := json.Unmarshal(b, &data); err != nil {
		debug.Log("permission", "rules file %s is corrupt (keeping NO rules from it, callers should fail closed): %v", path, err)
		return emptyRules(), fmt.Errorf("parse rules file %s: %w", path, err)
	}
	if data.ToolOverrides == nil {
		data.ToolOverrides = make(map[string]string)
	}
	if data.CommandAllowPatterns == nil {
		data.CommandAllowPatterns = []string{}
	}
	if data.CommandDenyPatterns == nil {
		data.CommandDenyPatterns = []string{}
	}
	return &data, nil
}

func SaveRules(path string, data *PermissionRulesFile) error {
	if data == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}

	sort.Strings(data.CommandAllowPatterns)
	sort.Strings(data.CommandDenyPatterns)

	b, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	// AtomicWriteFile uses a uniquely named temp file per writer, so two
	// processes saving at once can no longer interleave into a shared
	// path.tmp and then rename a half-written file into place.
	return util.AtomicWriteFile(path, b, 0644)
}

func SnapshotRules(p *ConfigPolicy, configDir string) *PermissionRulesFile {
	if p == nil {
		return nil
	}
	data := &PermissionRulesFile{
		ToolOverrides:        make(map[string]string),
		CommandAllowPatterns: []string{},
		CommandDenyPatterns:  []string{},
	}

	p.mu.RLock()
	for tool, d := range p.rules {
		switch d {
		case Allow:
			data.ToolOverrides[tool] = "allow"
		case Deny:
			data.ToolOverrides[tool] = "deny"
		}
	}

	var allowPats, denyPats []string
	if p.cmdRules != nil {
		// #5901: patterns are static per config load; memoize the pure
		// render instead of re-unescaping per snapshot call (~24GB/s churn).
		allowPats = userFriendlyPatternsCached(p.cmdRules.AllowPatterns())
		denyPats = userFriendlyPatternsCached(p.cmdRules.DenyPatterns())
	}
	p.mu.RUnlock()
	data.CommandAllowPatterns = allowPats
	data.CommandDenyPatterns = denyPats

	return data
}

func userFriendlyPatterns(regexPatterns []string) []string {
	out := make([]string, 0, len(regexPatterns))
	for _, re := range regexPatterns {
		s := re

		s = trimPrefix(s, "(?i)^")
		s = trimPrefix(s, "^")

		s = replaceAll(s, ".*", "*")

		s = unescapeRegex(s)
		out = append(out, s)
	}
	return out
}

func trimPrefix(s, prefix string) string {
	for len(prefix) > 0 && len(s) >= len(prefix) && s[:len(prefix)] == prefix {
		return s[len(prefix):]
	}
	return s
}

func replaceAll(s, old, new string) string {
	result := ""
	for i := 0; i < len(s); {
		if i+len(old) <= len(s) && s[i:i+len(old)] == old {
			result += new
			i += len(old)
		} else {
			result += string(s[i])
			i++
		}
	}
	return result
}

// patMemo caches userFriendlyPatterns results keyed by the pattern set
// content. Configured pattern sets are a small finite universe, so the map
// stays bounded without eviction (#5901).
var patMemo sync.Map

func userFriendlyPatternsCached(patterns []string) []string {
	if len(patterns) == 0 {
		return nil
	}
	key := strconv.Itoa(len(patterns)) + "\x00" + strings.Join(patterns, "\x00")
	if v, ok := patMemo.Load(key); ok {
		return v.([]string)
	}
	out := userFriendlyPatterns(patterns)
	v, _ := patMemo.LoadOrStore(key, out)
	return v.([]string)
}

func unescapeRegex(s string) string {
	result := ""
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {

			result += string(s[i+1])
			i++
		} else {
			result += string(s[i])
		}
	}
	return result
}

func (data *PermissionRulesFile) ApplyToPolicy(p *ConfigPolicy) {
	if data == nil || p == nil {
		return
	}
	for tool, d := range data.ToolOverrides {
		switch d {
		case "allow":
			p.SetOverride(tool, Allow)
		case "deny":
			p.SetOverride(tool, Deny)
		}
	}
	if len(data.CommandAllowPatterns) > 0 || len(data.CommandDenyPatterns) > 0 {
		rs := NewCommandRuleSetFromLists(data.CommandAllowPatterns, data.CommandDenyPatterns)
		p.SetCommandRuleSet(rs)
	}
}
