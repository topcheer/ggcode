package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/hooks"
	"gopkg.in/yaml.v3"
)

func (c *Config) effectiveFilePath(saveScope string) string {
	if saveScope == "instance" && c.instancePath != "" {
		return c.instancePath
	}
	return c.FilePath
}

func (c *Config) Save() error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	if strings.TrimSpace(c.FilePath) == "" {
		return fmt.Errorf("config file path is empty")
	}

	if err := GuardRealHomePath(c.FilePath, "Save()"); err != nil {
		return err
	}
	unlock := lockConfigFile(c.FilePath)
	defer unlock()
	if err := c.Validate(); err != nil {
		return err
	}

	extDir := filepath.Dir(c.FilePath)
	if extDir == "." {
		extDir = ConfigDir()
	}

	vendorsToSave := c.vendorsForGlobalSave()

	if err := saveExternalSections(c, extDir, vendorsToSave); err != nil {
		return fmt.Errorf("saving external sections: %w", err)
	}

	currentData, err := yaml.Marshal(c)
	if err != nil {
		return fmt.Errorf("marshaling config: %w", err)
	}
	currentRaw := map[string]interface{}{}
	if err := yaml.Unmarshal(currentData, &currentRaw); err != nil {
		return fmt.Errorf("parsing current config: %w", err)
	}

	delete(currentRaw, "vendors")
	delete(currentRaw, "im")
	delete(currentRaw, "mcp_servers")

	if c.globalSnap != nil && len(c.instanceFields) > 0 {
		for key := range c.instanceFields {
			delete(currentRaw, key)
		}
	}

	clearedInMemory := collectEmptyStringPaths(currentRaw)

	clearedZeros := endpointZeroClearPaths(c)
	cleanZeroYAMLValues(currentRaw)

	var data []byte
	existingData, readErr := os.ReadFile(c.FilePath)

	if readErr != nil && !os.IsNotExist(readErr) {
		return fmt.Errorf("reading existing config %s: %w", c.FilePath, readErr)
	}
	if readErr == nil && len(existingData) > 0 {

		existingRaw := map[string]interface{}{}
		if yamlErr := yaml.Unmarshal(existingData, &existingRaw); yamlErr == nil {

			// etunnel 全零值 = 显式清理（config delete etunnel 分支）。
			// 零值节被 omitempty 省略后 deepMergeYAMLMaps 会把盘上旧键
			// 当 dst-only 保留，导致"内存已清、盘上复活"；显式删除收敛。
			if c.ETunnel.Subdomain == "" && c.ETunnel.Token == "" && c.ETunnel.Plan == "" && len(c.ETunnel.Subdomains) == 0 {
				delete(existingRaw, "etunnel")
			}
			deepMergeYAMLMaps(existingRaw, currentRaw)
			// #5779: vendors/im/mcp_servers live in their own external files.
			// A stale section left in the main file (failed external migration,
			// restored backup, hand edit, downgrade write-back) has no
			// self-heal path: Load prefers main-file values over the external
			// files and the merge above never removes dst-only keys, so the
			// residue was rewritten verbatim on every Save. Drop the sections
			// so each Save converges the main file back to the external-file
			// layout.
			delete(existingRaw, "vendors")
			delete(existingRaw, "im")
			delete(existingRaw, "mcp_servers")

			applyClearedTombstones(existingRaw, c.diskStrSnap, clearedInMemory)

			applyZeroNumberClears(existingRaw, clearedZeros)
			// A hook event emptied in memory (the TUI's /hooks delete of its
			// last hook) must not resurrect from disk: cleanZeroYAMLValues dropped
			// the empty list before the merge, so the on-disk list survived as a
			// destination-only key. Instance-managed hooks are excluded from
			// the written section above, so the global file keeps its lists.
			if !c.instanceFields["hooks"] {
				applyEmptyHookLists(existingRaw, c.Hooks)
			}
			merged, marshalErr := yaml.Marshal(existingRaw)
			if marshalErr != nil {
				return fmt.Errorf("marshaling merged config: %w", marshalErr)
			}
			data = stripDefaultsFromYAML(merged)
		} else {

			fallbackData, marshalErr := yaml.Marshal(currentRaw)
			if marshalErr != nil {
				return fmt.Errorf("marshaling config for fallback write: %w", marshalErr)
			}
			data = stripDefaultsFromYAML(fallbackData)
		}
	} else {

		fullData, marshalErr := yaml.Marshal(currentRaw)
		if marshalErr != nil {
			return fmt.Errorf("marshaling config for first write: %w", marshalErr)
		}
		data = stripDefaultsFromYAML(fullData)
	}

	if err := writeSecureConfigFile(c.FilePath, data); err != nil {
		return err
	}

	if migrated, migrateErr := MigratePlaintextAPIKeys(c.FilePath); migrateErr != nil {
		return fmt.Errorf("config saved, but migrating plaintext API keys out of %s failed (they remain readable on disk): %w", c.FilePath, migrateErr)
	} else if len(migrated) > 0 {
		if err := recompactConfigFile(c.FilePath); err != nil {
			debug.Log("config", "Save: recompact error: %v", err)
		}
	}

	if migrated, migrateErr := MigrateVendorsFilePlaintextAPIKeys(VendorsPath(extDir), ""); migrateErr != nil {

		return fmt.Errorf("config saved, but migrating plaintext API keys out of vendors.yaml failed (they remain readable on disk): %w", migrateErr)
	} else if len(migrated) > 0 {
		debug.Log("config", "Save: migrated %d plaintext API keys out of vendors.yaml", len(migrated))
	}

	// The snapshot mirrors what the global file now holds, so a later save in the
	// same session does not revert these definitions again.
	if c.globalSnap != nil {
		c.globalSnap.Vendors = vendorsToSave
		c.globalVendorEdits = nil
	}
	return nil
}

// vendorsForGlobalSave returns the vendor definitions to write to the global
// vendors.yaml at the end of Save.
//
// With an instance config attached, globalSnap decides WHICH vendors are global
// (#4262: a workspace override must not leak into the shared file). But the
// snapshot alone must not decide the VALUES: a vendor edited during this session
// in the global scope is written from the live config. Writing the load-time
// copy instead silently discarded the edit - most visibly a custom endpoint
// added through the config tool, which vanished from vendors.yaml while the
// selection pointing at it was persisted to ggcode.yaml, so the next start died
// on `endpoint "x" is not configured for vendor "y"` with no way back in.
func (c *Config) vendorsForGlobalSave() map[string]VendorConfig {
	if c == nil {
		return nil
	}
	if c.globalSnap == nil {
		return c.Vendors
	}
	out := make(map[string]VendorConfig, len(c.Vendors))
	for name, cur := range c.Vendors {
		// Edited in the global scope this session: the live definition is the
		// truth. This check comes first because a vendor CREATED after load
		// (ggcode onboard custom provider, POST /api/vendors) has no snapshot
		// entry at all - testing the snapshot first dropped it, the selection
		// pointing at it was still persisted, and the next start died on
		// `vendor "x" is not configured`.
		if c.globalVendorEdits[name] {
			out[name] = cur
			continue
		}
		snap, isGlobal := c.globalSnap.Vendors[name]
		if !isGlobal {
			// Only ever came from the workspace instance file: stays out of
			// the shared config (#4262).
			continue
		}

		// Unedited vendor: the snapshot is the global truth, except for endpoints
		// added to an already-global vendor after load. Those are new definitions
		// the caller just wrote (CLI /provider --add-endpoint mutates the map
		// directly), and dropping them here would leave a dangling selection.
		merged := snap

		// Capacity hint only. Sizing it from max() rather than len(a)+len(b)
		// keeps the count a single length: the endpoint maps come from
		// user-editable YAML, and an additive count in an allocation is
		// reported as a potential integer overflow (CodeQL). The union may be
		// larger; the map simply grows.
		merged.Endpoints = make(map[string]EndpointConfig, max(len(snap.Endpoints), len(cur.Endpoints)))
		for epName, ep := range snap.Endpoints {
			merged.Endpoints[epName] = ep
		}
		for epName, ep := range cur.Endpoints {
			if _, existed := snap.Endpoints[epName]; !existed {
				merged.Endpoints[epName] = ep
			}
		}
		out[name] = merged
	}
	return out
}

// markVendorEdited records that a vendor definition changed in the GLOBAL scope,
// so the next Save writes it out instead of the stale load-time snapshot. Edits
// made in the instance scope are persisted to the workspace instance file and
// must keep the global snapshot value (#4262).
func (c *Config) markVendorEdited(vendor string) {
	if c == nil || vendor == "" {
		return
	}
	if c.saveScope == "instance" {
		return
	}
	if c.globalVendorEdits == nil {
		c.globalVendorEdits = make(map[string]bool)
	}
	c.globalVendorEdits[vendor] = true
}

func deepMergeYAMLMaps(dst, src map[string]interface{}) {
	for key, srcVal := range src {

		if srcVal == nil {
			delete(dst, key)
			continue
		}
		if dstVal, exists := dst[key]; exists {
			srcMap, srcIsMap := srcVal.(map[string]interface{})
			dstMap, dstIsMap := dstVal.(map[string]interface{})
			if srcIsMap && dstIsMap {
				deepMergeYAMLMaps(dstMap, srcMap)
				continue
			}
		}
		dst[key] = srcVal
	}
}

// tombstonePathSep encodes multi-segment YAML paths as flat map keys for
// the disk string snapshot. It must never occur inside a real key segment:
// YAML mapping keys cannot contain NUL bytes, so unlike "." - which endpoint
// names such as "github.com" legitimately contain - it cannot shatter a
// path (#5779).
const tombstonePathSep = "\x00"

func tombstoneKey(parts []string) string {
	return strings.Join(parts, tombstonePathSep)
}

// snapshotDiskStringKeys records the non-empty string leaves of the on-disk
// main config, keyed by tombstoneKey-encoded path segments.
func snapshotDiskStringKeys(m map[string]interface{}) map[string]string {
	out := map[string]string{}
	var walk func(prefix []string, cur map[string]interface{})
	walk = func(prefix []string, cur map[string]interface{}) {
		for k, v := range cur {
			switch val := v.(type) {
			case string:
				if val != "" {
					out[tombstoneKey(append(append([]string{}, prefix...), k))] = val
				}
			case map[string]interface{}:
				walk(append(append([]string{}, prefix...), k), val)
			}
		}
	}
	walk(nil, m)
	return out
}

// endpointZeroClearPaths returns the paths of endpoint fields that are 0
// in memory and therefore must be cleared from the on-disk main config
// (#4506: "A value of 0 means 'unset' and will clear the field"). Paths are
// segment lists, not dot-joined strings: endpoint names may contain dots
// (e.g. "github.com") and a dot-joined path cannot be split back
// unambiguously (#5779).
func endpointZeroClearPaths(c *Config) [][]string {
	out := [][]string{}
	if c == nil {
		return out
	}
	for vName, vc := range c.Vendors {
		for eName, ep := range vc.Endpoints {
			if ep.ContextWindow == 0 {
				out = append(out, []string{"vendors", vName, "endpoints", eName, "context_window"})
			}
			if ep.MaxTokens == 0 {
				out = append(out, []string{"vendors", vName, "endpoints", eName, "max_tokens"})
			}
		}
	}
	return out
}

func applyZeroNumberClears(existingRaw map[string]interface{}, zeros [][]string) {
	for _, segs := range zeros {
		if _, exists := yamlPathLookup(existingRaw, segs); exists {
			yamlPathDelete(existingRaw, segs)
		}
	}
}

func collectEmptyStringPaths(m map[string]interface{}) [][]string {
	out := [][]string{}
	var walk func(prefix []string, cur map[string]interface{})
	walk = func(prefix []string, cur map[string]interface{}) {
		for k, v := range cur {
			switch val := v.(type) {
			case string:
				if val == "" {
					out = append(out, append(append([]string{}, prefix...), k))
				}
			case map[string]interface{}:
				walk(append(append([]string{}, prefix...), k), val)
			}
		}
	}
	walk(nil, m)
	return out
}

func applyClearedTombstones(existingRaw map[string]interface{}, snap map[string]string, cleared [][]string) {
	if len(snap) == 0 || len(cleared) == 0 {
		return
	}
	for _, segs := range cleared {
		loadedVal, wasOnDisk := snap[tombstoneKey(segs)]
		if !wasOnDisk || strings.Contains(loadedVal, "${") {
			continue
		}
		curVal, exists := yamlPathLookup(existingRaw, segs)
		if !exists {
			continue
		}
		curStr, isStr := curVal.(string)
		if !isStr || curStr != loadedVal {
			continue
		}
		yamlPathDelete(existingRaw, segs)
	}
}

// applyEmptyHookLists deletes the on-disk hook lists that are empty in the
// in-memory config. Save() merges the new YAML into the on-disk map and
// cleanZeroYAMLValues has already dropped empty lists from the new side, so
// without this the on-disk list came back on the next load.
func applyEmptyHookLists(existingRaw map[string]interface{}, cfg hooks.HookConfig) {
	onDisk, ok := existingRaw["hooks"].(map[string]interface{})
	if !ok {
		return
	}
	lists := map[string][]hooks.Hook{
		"on_user_message": cfg.OnUserMessage, "pre_tool_use": cfg.PreToolUse,
		"post_tool_use": cfg.PostToolUse, "on_agent_stop": cfg.OnAgentStop,
		"on_stream_stop": cfg.OnStreamStop, "on_compaction": cfg.OnCompaction,
		"pre_compact": cfg.PreCompact, "on_session_start": cfg.OnSessionStart,
		"on_session_end": cfg.OnSessionEnd,
	}
	for key, list := range lists {
		if len(list) == 0 {
			delete(onDisk, key)
		}
	}
	if len(onDisk) == 0 {
		delete(existingRaw, "hooks")
	}
}

// yamlPathLookup walks m along the given path segments. Segments must
// come from structured knowledge of the map layout, never from splitting a
// joined string on ".": mapping keys such as endpoint names may themselves
// contain dots (#5779).
func yamlPathLookup(m map[string]interface{}, parts []string) (interface{}, bool) {
	var cur interface{} = m
	for _, p := range parts {
		cm, ok := cur.(map[string]interface{})
		if !ok {
			return nil, false
		}
		v, exists := cm[p]
		if !exists {
			return nil, false
		}
		cur = v
	}
	return cur, true
}

func yamlPathDelete(m map[string]interface{}, parts []string) {
	if len(parts) == 0 {
		return
	}
	if len(parts) > 1 {
		if next, ok := m[parts[0]].(map[string]interface{}); ok {
			yamlPathDelete(next, parts[1:])
			if len(next) == 0 {
				delete(m, parts[0])
			}
		}
		return
	}
	delete(m, parts[0])
}

func cleanZeroYAMLValues(m map[string]interface{}) {
	for k, v := range m {
		switch val := v.(type) {
		case nil:
			delete(m, k)
		case string:
			if val == "" {
				delete(m, k)
			}
		case int:
			if val == 0 {
				delete(m, k)
			}
		case int64:
			if val == 0 {
				delete(m, k)
			}
		case float64:
			if val == 0 {
				delete(m, k)
			}
		case []interface{}:
			if len(val) == 0 {
				delete(m, k)
			}
		case map[string]interface{}:
			cleanZeroYAMLValues(val)
			if len(val) == 0 {
				delete(m, k)
			}
		}
	}
}

func (c *Config) patchConfigFile(patch func(raw map[string]interface{})) error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	fp := c.effectiveFilePath(c.saveScope)
	if strings.TrimSpace(fp) == "" {
		return fmt.Errorf("config file path is empty")
	}
	unlock := lockConfigFile(fp)
	defer unlock()

	raw := map[string]interface{}{}
	data, err := os.ReadFile(fp)
	if err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("reading config %s: %w", fp, err)
		}

	} else if len(data) > 0 {
		if err := yaml.Unmarshal(data, &raw); err != nil {
			return fmt.Errorf("parsing config %s: %w", fp, err)
		}
	}

	patch(raw)

	updated, err := yaml.Marshal(raw)
	if err != nil {
		return fmt.Errorf("marshaling config: %w", err)
	}
	if err := writeSecureConfigFile(fp, updated); err != nil {
		return err
	}

	if c.saveScope == "instance" && c.instanceDir != "" {
		hash := filepath.Base(c.instanceDir)
		if _, migrateErr := MigrateInstancePlaintextAPIKeys(fp, hash); migrateErr != nil {
			debug.Log("config", "patchConfigFile: instance migration error: %v", migrateErr)
		}
	} else {
		if _, migrateErr := MigratePlaintextAPIKeys(fp); migrateErr != nil {
			debug.Log("config", "patchConfigFile: migration error: %v", migrateErr)
		}
	}

	return nil
}

func (c *Config) SaveLanguagePreference(lang string) error {
	lang = strings.TrimSpace(lang)
	if lang == "" {
		return fmt.Errorf("language must not be empty")
	}
	if err := c.patchConfigFile(func(raw map[string]interface{}) {
		raw["language"] = lang
	}); err != nil {
		return err
	}
	c.Language = lang
	c.FirstRun = false
	return nil
}

func (c *Config) SaveImpersonation(imp ImpersonationConfig) error {
	return c.patchConfigFile(func(raw map[string]interface{}) {
		if imp.Preset == "" && imp.CustomVersion == "" && len(imp.CustomHeaders) == 0 {
			delete(raw, "impersonation")
		} else {
			impMap := map[string]interface{}{}
			if imp.Preset != "" {
				impMap["preset"] = imp.Preset
			}
			if imp.CustomVersion != "" {
				impMap["custom_version"] = imp.CustomVersion
			}
			if len(imp.CustomHeaders) > 0 {
				impMap["custom_headers"] = imp.CustomHeaders
			}
			raw["impersonation"] = impMap
		}
	})
}

func (c *Config) SidebarVisible() bool {
	if c == nil || c.UI.SidebarVisible == nil {
		return false
	}
	return *c.UI.SidebarVisible
}

func (c *Config) SaveSidebarPreference(visible bool) error {
	if err := c.patchConfigFile(func(raw map[string]interface{}) {
		uiRaw, _ := raw["ui"].(map[string]interface{})
		if uiRaw == nil {
			uiRaw = map[string]interface{}{}
		}
		uiRaw["sidebar_visible"] = visible
		raw["ui"] = uiRaw
	}); err != nil {
		return err
	}
	c.UI.SidebarVisible = boolPtr(visible)
	c.FirstRun = false
	return nil
}

func (c *Config) SaveDefaultModePreference(mode string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {

	case "supervised", "auto", "bypass", "autopilot":
	default:
		return fmt.Errorf("default_mode %q must be supervised or bypass (legacy aliases auto/autopilot normalize; plan is tool-internal)", mode)
	}
	if err := c.patchConfigFile(func(raw map[string]interface{}) {
		raw["default_mode"] = mode
	}); err != nil {
		return err
	}
	c.DefaultMode = mode
	c.FirstRun = false
	return nil
}

func (c *Config) SaveA2AEnabled(enabled bool) error {
	if err := c.patchConfigFile(func(raw map[string]interface{}) {
		a2aMap, _ := raw["a2a"].(map[string]interface{})
		if a2aMap == nil {
			a2aMap = map[string]interface{}{}
		}
		a2aMap["disabled"] = !enabled
		raw["a2a"] = a2aMap
	}); err != nil {
		return err
	}
	c.A2A.Disabled = !enabled
	return nil
}

func (c *Config) AddIMTarget(adapterName string, target IMTargetConfig) error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	c.imAdaptersMu.Lock()
	defer c.imAdaptersMu.Unlock()
	adapterName = strings.TrimSpace(adapterName)
	if adapterName == "" {
		return fmt.Errorf("adapter name is required")
	}
	if c.IM.Adapters == nil {
		return fmt.Errorf("IM adapters are not configured")
	}
	adapter, ok := c.IM.Adapters[adapterName]
	if !ok {
		return fmt.Errorf("IM adapter %q is not configured", adapterName)
	}
	target.ID = strings.TrimSpace(target.ID)
	target.Label = strings.TrimSpace(target.Label)
	target.Channel = strings.TrimSpace(target.Channel)
	target.Thread = strings.TrimSpace(target.Thread)
	if target.ID == "" {
		return fmt.Errorf("target id is required")
	}
	if target.Channel == "" {
		return fmt.Errorf("channel is required")
	}
	replaced := false
	for i := range adapter.Targets {
		if strings.EqualFold(strings.TrimSpace(adapter.Targets[i].ID), target.ID) {
			adapter.Targets[i] = target
			replaced = true
			break
		}
	}
	if !replaced {
		adapter.Targets = append(adapter.Targets, target)
	}
	c.IM.Adapters[adapterName] = adapter

	targetData, _ := yaml.Marshal(target)
	targetMap := map[string]interface{}{}
	yaml.Unmarshal(targetData, &targetMap)
	return c.patchIMAdapterUnlocked(adapterName, func(a map[string]interface{}) {
		targets, _ := a["targets"].([]interface{})

		found := false
		for i, t := range targets {
			if tm, ok := t.(map[string]interface{}); ok {
				if id, _ := tm["id"].(string); strings.EqualFold(strings.TrimSpace(id), target.ID) {
					targets[i] = targetMap
					found = true
					break
				}
			}
		}
		if !found {
			targets = append(targets, targetMap)
		}
		a["targets"] = targets
	})
}

func (c *Config) AddIMAdapter(name string, adapter IMAdapterConfig) error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	c.imAdaptersMu.Lock()
	defer c.imAdaptersMu.Unlock()
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("adapter name is required")
	}
	adapter.Platform = strings.TrimSpace(adapter.Platform)
	if adapter.Platform == "" {
		return fmt.Errorf("adapter platform is required")
	}
	if c.IM.Adapters == nil {
		c.IM.Adapters = make(map[string]IMAdapterConfig)
	}
	if _, exists := c.IM.Adapters[name]; exists {
		return fmt.Errorf("IM adapter %q already exists", name)
	}
	c.IM.Adapters[name] = adapter

	c.IM.Enabled = true

	adapterData, _ := yaml.Marshal(adapter)
	adapterMap := map[string]interface{}{}
	yaml.Unmarshal(adapterData, &adapterMap)
	if c.saveScope == "instance" {
		return c.patchConfigFile(func(raw map[string]interface{}) {
			imRaw, _ := raw["im"].(map[string]interface{})
			if imRaw == nil {
				imRaw = map[string]interface{}{}
			}
			adaptersRaw, _ := imRaw["adapters"].(map[string]interface{})
			if adaptersRaw == nil {
				adaptersRaw = map[string]interface{}{}
			}
			adaptersRaw[name] = adapterMap
			imRaw["adapters"] = adaptersRaw
			imRaw["enabled"] = true
			raw["im"] = imRaw
		})
	}
	return c.patchExternalFile("im", func(raw map[string]interface{}) {
		adaptersRaw, _ := raw["adapters"].(map[string]interface{})
		if adaptersRaw == nil {
			adaptersRaw = map[string]interface{}{}
		}
		adaptersRaw[name] = adapterMap
		raw["adapters"] = adaptersRaw
		raw["enabled"] = true
	})
}

func (c *Config) RemoveIMAdapter(name string) error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	c.imAdaptersMu.Lock()
	defer c.imAdaptersMu.Unlock()
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("adapter name is required")
	}
	if c.IM.Adapters == nil {
		return fmt.Errorf("IM adapter %q not found", name)
	}
	if _, exists := c.IM.Adapters[name]; !exists {
		return fmt.Errorf("IM adapter %q not found", name)
	}
	delete(c.IM.Adapters, name)
	if c.saveScope == "instance" {
		return c.patchConfigFile(func(raw map[string]interface{}) {
			if imRaw, ok := raw["im"].(map[string]interface{}); ok {
				if adaptersRaw, ok := imRaw["adapters"].(map[string]interface{}); ok {
					delete(adaptersRaw, name)
				}
			}
		})
	}
	return c.patchExternalFile("im", func(raw map[string]interface{}) {
		if adaptersRaw, ok := raw["adapters"].(map[string]interface{}); ok {
			delete(adaptersRaw, name)
		}
	})
}

func (c *Config) SetIMAdapterEnabled(name string, enabled bool) error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	c.imAdaptersMu.Lock()
	defer c.imAdaptersMu.Unlock()
	name = strings.TrimSpace(name)
	if c.IM.Adapters == nil {
		return fmt.Errorf("IM adapter %q not found", name)
	}
	adapter, ok := c.IM.Adapters[name]
	if !ok {
		return fmt.Errorf("IM adapter %q not found", name)
	}
	adapter.Enabled = enabled
	c.IM.Adapters[name] = adapter
	return c.patchIMAdapterUnlocked(name, func(a map[string]interface{}) {
		a["enabled"] = enabled
	})
}

// ValidIMOutputModes are the output modes an IM channel can run in ("" means
// inherit for the per-adapter override).
var ValidIMOutputModes = map[string]bool{"verbose": true, "quiet": true, "summary": true}

func validateIMOutputMode(mode string) error {
	mode = strings.TrimSpace(mode)
	if mode != "" && !ValidIMOutputModes[mode] {
		return fmt.Errorf("invalid IM output mode %q (verbose, quiet or summary)", mode)
	}
	return nil
}

// SetIMAdapterOutputMode sets one adapter's output_mode override ("" = inherit
// the global im.output_mode) and patches it into the saved config, like
// SetIMAdapterEnabled. The override decides what the adapter's channel
// receives at delivery (tui2-retirement S4#18).
func (c *Config) SetIMAdapterOutputMode(name, mode string) error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	if err := validateIMOutputMode(mode); err != nil {
		return err
	}
	mode = strings.TrimSpace(mode)
	c.imAdaptersMu.Lock()
	defer c.imAdaptersMu.Unlock()
	name = strings.TrimSpace(name)
	if c.IM.Adapters == nil {
		return fmt.Errorf("IM adapter %q not found", name)
	}
	adapter, ok := c.IM.Adapters[name]
	if !ok {
		return fmt.Errorf("IM adapter %q not found", name)
	}
	adapter.OutputMode = mode
	c.IM.Adapters[name] = adapter
	return c.patchIMAdapterUnlocked(name, func(a map[string]interface{}) {
		if mode == "" {
			delete(a, "output_mode")
		} else {
			a["output_mode"] = mode
		}
	})
}

// SetIMOutputMode sets the global im.output_mode and saves the config, like
// the im.output_mode config key does (config_access setIMSectionKey).
func (c *Config) SetIMOutputMode(mode string) error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	if err := validateIMOutputMode(mode); err != nil {
		return err
	}
	c.imAdaptersMu.Lock()
	c.IM.OutputMode = strings.TrimSpace(mode)
	scope := c.GetSaveScope()
	c.imAdaptersMu.Unlock()
	return c.SaveScoped(scope)
}

func (c *Config) SetIMAdapterExtra(name, key, value string) error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	c.imAdaptersMu.Lock()
	defer c.imAdaptersMu.Unlock()
	name = strings.TrimSpace(name)
	key = strings.TrimSpace(key)
	if key == "" {
		return fmt.Errorf("key is required")
	}
	if c.IM.Adapters == nil {
		return fmt.Errorf("IM adapter %q not found", name)
	}
	adapter, ok := c.IM.Adapters[name]
	if !ok {
		return fmt.Errorf("IM adapter %q not found", name)
	}
	if adapter.Extra == nil {
		adapter.Extra = make(map[string]interface{})
	}
	adapter.Extra[key] = value
	c.IM.Adapters[name] = adapter
	return c.patchIMAdapterUnlocked(name, func(a map[string]interface{}) {
		extra, _ := a["extra"].(map[string]interface{})
		if extra == nil {
			extra = map[string]interface{}{}
		}
		extra[key] = value
		a["extra"] = extra
	})
}

func (c *Config) SetIMAdapterEnv(name, key, value string) error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	c.imAdaptersMu.Lock()
	defer c.imAdaptersMu.Unlock()
	name = strings.TrimSpace(name)
	key = strings.TrimSpace(key)
	if key == "" {
		return fmt.Errorf("key is required")
	}
	if c.IM.Adapters == nil {
		return fmt.Errorf("IM adapter %q not found", name)
	}
	adapter, ok := c.IM.Adapters[name]
	if !ok {
		return fmt.Errorf("IM adapter %q not found", name)
	}
	if adapter.Env == nil {
		adapter.Env = make(map[string]string)
	}
	adapter.Env[key] = value
	c.IM.Adapters[name] = adapter
	return c.patchIMAdapterUnlocked(name, func(a map[string]interface{}) {
		env, _ := a["env"].(map[string]interface{})
		if env == nil {
			env = map[string]interface{}{}
		}
		env[key] = value
		a["env"] = env
	})
}

func (c *Config) PatchIMAdapter(name string, patch func(adapter map[string]interface{})) error {
	c.imAdaptersMu.Lock()
	defer c.imAdaptersMu.Unlock()
	return c.patchIMAdapterUnlocked(name, patch)
}

// DeleteIMAdapterEnv removes one env key from an adapter, in memory and on
// disk, like SetIMAdapterEnv does for a value (S4#21).
func (c *Config) DeleteIMAdapterEnv(name, key string) error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	c.imAdaptersMu.Lock()
	defer c.imAdaptersMu.Unlock()
	name = strings.TrimSpace(name)
	key = strings.TrimSpace(key)
	if key == "" {
		return fmt.Errorf("key is required")
	}
	adapter, ok := c.IM.Adapters[name]
	if !ok {
		return fmt.Errorf("IM adapter %q not found", name)
	}
	delete(adapter.Env, key)
	c.IM.Adapters[name] = adapter
	return c.patchIMAdapterUnlocked(name, func(a map[string]interface{}) {
		if env, ok := a["env"].(map[string]interface{}); ok {
			delete(env, key)
		}
	})
}

func (c *Config) patchIMAdapterUnlocked(name string, patch func(adapter map[string]interface{})) error {

	if c.saveScope == "instance" {
		return c.patchConfigFile(func(raw map[string]interface{}) {
			imRaw, _ := raw["im"].(map[string]interface{})
			if imRaw == nil {
				imRaw = map[string]interface{}{}
			}
			adaptersRaw, _ := imRaw["adapters"].(map[string]interface{})
			if adaptersRaw == nil {
				adaptersRaw = map[string]interface{}{}
			}
			adapterRaw, _ := adaptersRaw[name].(map[string]interface{})
			if adapterRaw == nil {
				adapterRaw = map[string]interface{}{}
			}
			patch(adapterRaw)
			adaptersRaw[name] = adapterRaw
			imRaw["adapters"] = adaptersRaw
			raw["im"] = imRaw
		})
	}

	configDir := c.externalConfigDir()
	imPath := IMPath(configDir)

	unlock := lockConfigFile(imPath)
	defer unlock()

	raw := map[string]interface{}{}
	// existingRaw is the file as it was on disk; it keeps the ${VAR}
	// references the in-memory config (and therefore a patch) carries expanded.
	existingRaw := map[string]interface{}{}
	data, err := os.ReadFile(imPath)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("reading im config %s: %w", imPath, err)
	}
	if len(data) > 0 {

		if err := yaml.Unmarshal(data, &raw); err != nil {
			return fmt.Errorf("parsing im config %s: %w", imPath, err)
		}
		if err := yaml.Unmarshal(data, &existingRaw); err != nil {
			return fmt.Errorf("parsing im config %s: %w", imPath, err)
		}
	}

	adaptersRaw, _ := raw["adapters"].(map[string]interface{})
	if adaptersRaw == nil {
		adaptersRaw = map[string]interface{}{}
	}
	adapterRaw, _ := adaptersRaw[name].(map[string]interface{})
	if adapterRaw == nil {
		adapterRaw = map[string]interface{}{}
	}
	patch(adapterRaw)
	adaptersRaw[name] = adapterRaw
	raw["adapters"] = adaptersRaw

	return writeIMExternalFile(imPath, existingRaw, raw)
}

func (c *Config) patchExternalFile(section string, patch func(raw map[string]interface{})) error {
	configDir := c.externalConfigDir()
	path := externalFilePath(configDir, section)

	unlock := lockConfigFile(path)
	defer unlock()

	raw := map[string]interface{}{}
	existingRaw := map[string]interface{}{}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {

		return fmt.Errorf("reading %s: %w", section, err)
	}
	if len(data) > 0 {

		if err := yaml.Unmarshal(data, &raw); err != nil {
			return fmt.Errorf("parsing %s: %w", section, err)
		}
		if section == "im" {
			if err := yaml.Unmarshal(data, &existingRaw); err != nil {
				return fmt.Errorf("parsing %s: %w", section, err)
			}
		}
	}

	patch(raw)

	// im.yaml holds secrets: a patch carries the in-memory (expanded) values,
	// so finish it the way SaveIMConfig finishes a full save.
	if section == "im" {
		return writeIMExternalFile(path, existingRaw, raw)
	}

	out, err := yaml.Marshal(raw)
	if err != nil {
		return fmt.Errorf("marshaling %s: %w", section, err)
	}
	return writeSecureConfigFile(path, out)
}

// writeIMExternalFile finishes an im.yaml patch the way SaveIMConfig finishes
// a full save: values the file held as ${VAR} references go back to those
// references (the in-memory config carries the expanded secret, and the IM
// form pre-fills from it, so a plain rewrite would put the secret back in
// plaintext), and whatever is still plaintext is migrated into keys.env.
func writeIMExternalFile(imPath string, existingRaw, raw map[string]interface{}) error {
	if len(existingRaw) > 0 {
		if restored, ok := restoreEnvRefs(existingRaw, raw, runtimeEnvLookup(nil)).(map[string]interface{}); ok {
			raw = restored
		}
	}
	out, err := yaml.Marshal(raw)
	if err != nil {
		return fmt.Errorf("marshaling im config: %w", err)
	}
	if err := writeSecureConfigFile(imPath, out); err != nil {
		return err
	}
	if migrated, migrateErr := MigrateIMFilePlaintextAPIKeys(imPath, ""); migrateErr != nil {
		return fmt.Errorf("im.yaml saved, but migrating plaintext secrets out of %s failed (they remain readable on disk): %w", imPath, migrateErr)
	} else if len(migrated) > 0 {
		debug.Log("config", "im.yaml patch: migrated %d plaintext secrets out of im.yaml", len(migrated))
	}
	return nil
}

func (c *Config) externalConfigDir() string {

	if c.saveScope == "instance" && c.instanceDir != "" {
		return c.instanceDir
	}
	d := filepath.Dir(c.FilePath)
	if d == "." {
		return ConfigDir()
	}
	return d
}

func recompactConfigFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	data = stripDefaultsFromYAML(data)
	return writeSecureConfigFile(path, data)
}

func stripDefaultsFromYAML(data []byte) []byte {
	if len(data) == 0 {
		return data
	}
	raw := map[string]interface{}{}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return data
	}
	defaults := DefaultConfig()
	defaultsData, err := yaml.Marshal(defaults)
	if err != nil {
		return data
	}
	defaultsRaw := map[string]interface{}{}
	if err := yaml.Unmarshal(defaultsData, &defaultsRaw); err != nil {
		return data
	}
	if vendorsRaw, ok := raw["vendors"].(map[string]interface{}); ok {
		if defaultVendors, ok := defaultsRaw["vendors"].(map[string]interface{}); ok {
			for vName, vVal := range vendorsRaw {
				if defaultV, exists := defaultVendors[vName]; exists {
					if yamlEqual(vVal, defaultV) {
						delete(vendorsRaw, vName)
					}
				}
			}
			if len(vendorsRaw) == 0 {
				delete(raw, "vendors")
			}
		}
	}
	for _, key := range []string{"mcp_servers", "plugins", "tool_permissions"} {
		if val, ok := raw[key]; ok {
			if defaultVal, ok := defaultsRaw[key]; ok {
				if yamlEqual(val, defaultVal) {
					delete(raw, key)
				}
			}
		}
	}
	if ad, ok := raw["allowed_dirs"].([]interface{}); ok {
		if dad, ok := defaultsRaw["allowed_dirs"].([]interface{}); ok {
			if yamlEqual(ad, dad) {
				delete(raw, "allowed_dirs")
			}
		}
	}
	cleaned, err := yaml.Marshal(raw)
	if err != nil {
		return data
	}
	return compactArraysInYAML(cleaned)
}

func compactArraysInYAML(data []byte) []byte {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return data
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return data
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return data
	}
	compactKeys := map[string]bool{"models": true, "tags": true}
	for i := 0; i < len(root.Content); i += 2 {
		key := root.Content[i]
		val := root.Content[i+1]
		if key.Value == "vendors" && val.Kind == yaml.MappingNode {
			for j := 0; j < len(val.Content); j += 2 {
				vendorVal := val.Content[j+1]
				if vendorVal.Kind != yaml.MappingNode {
					continue
				}
				for k := 0; k < len(vendorVal.Content); k += 2 {
					if vendorVal.Content[k].Value == "endpoints" && vendorVal.Content[k+1].Kind == yaml.MappingNode {
						endpoints := vendorVal.Content[k+1]
						for m := 0; m < len(endpoints.Content); m += 2 {
							epVal := endpoints.Content[m+1]
							if epVal.Kind != yaml.MappingNode {
								continue
							}
							for n := 0; n < len(epVal.Content); n += 2 {
								if compactKeys[epVal.Content[n].Value] && epVal.Content[n+1].Kind == yaml.SequenceNode {
									epVal.Content[n+1].Style = yaml.FlowStyle
								}
							}
						}
					}
				}
			}
		}
	}
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return data
	}
	return out
}

func yamlEqual(a, b interface{}) bool {
	aData, errA := yaml.Marshal(a)
	bData, errB := yaml.Marshal(b)
	if errA != nil || errB != nil {
		return false
	}
	return string(aData) == string(bData)
}
