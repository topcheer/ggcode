package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/topcheer/ggcode/internal/debug"
	"gopkg.in/yaml.v3"
)

func externalFilePath(configDir, section string) string {
	return filepath.Join(configDir, section+".yaml")
}

func VendorsPath(configDir string) string {
	return externalFilePath(configDir, "vendors")
}

func IMPath(configDir string) string {
	return externalFilePath(configDir, "im")
}

func MCPServersPath(configDir string) string {
	return externalFilePath(configDir, "mcp_servers")
}

func MCPDeletedPath(configDir string) string {
	return externalFilePath(configDir, "mcp_deleted")
}

func LoadMCPDeleted(configDir string) []string {
	data, err := os.ReadFile(MCPDeletedPath(configDir))
	if err != nil {
		return nil
	}
	var names []string
	if err := yaml.Unmarshal(data, &names); err != nil {
		return nil
	}
	return names
}

func SaveMCPDeleted(configDir string, names []string) error {
	path := MCPDeletedPath(configDir)
	if len(names) == 0 {
		if fileExists(path) {
			return os.Remove(path)
		}
		return nil
	}
	out, err := yaml.Marshal(names)
	if err != nil {
		return err
	}
	return writeSecureConfigFile(path, out)
}

func loadExternalSections(cfg *Config, mainConfigPath string) {
	configDir := filepath.Dir(mainConfigPath)
	if configDir == "." {
		configDir = ConfigDir()
	}

	vendorsPath := VendorsPath(configDir)
	imPath := IMPath(configDir)
	mcpPath := MCPServersPath(configDir)

	if data, err := os.ReadFile(vendorsPath); err == nil {
		if v := loadVendorsFile(vendorsPath); v != nil {
			// The baked-limits migration is one-shot: a vendors.yaml whose
			// hash matches the sidecar marker was written by a build that
			// never bakes, so nothing in it is a bake (a user's explicit
			// value that happens to equal one is kept). A missing or stale
			// marker means an older build or a hand edit produced the file:
			// migrate, and say so.
			migrate := !vendorsLimitsMigrated(vendorsPath, data)
			// A vendors: section still in the main config next to the file
			// is the legacy location; the file is the newer one and its
			// values sit on top. But the main unmarshal already put the
			// section's values under the file's, where a bake in it would
			// pass for the default (the migration gate sees a non-zero base)
			// and reach the file for good. The section is therefore re-read
			// raw and fed through the same merge first: a bake in it drops
			// and is noticed on this load, like one in the file.
			onDisk := v
			if section := loadMainVendorsSection(mainConfigPath); len(section) > 0 {
				cfg.Vendors = DefaultConfig().Vendors
				cfg.Vendors = mergeVendors(cfg.Vendors, section, true)
				mergeDefaultEndpoints(cfg, DefaultConfig()) // the legacy gateway fold, as for the main section
				onDisk = unionVendors(section, v)           // the on-disk view, for the notice
			}
			cfg.Vendors = mergeVendors(cfg.Vendors, v, migrate)
			noteLimitMigration(DefaultConfig().Vendors, onDisk, cfg.Vendors)
		}
	} else if hasMainSection(mainConfigPath, "vendors") {
		// The section moves to vendors.yaml as is - with whatever an older
		// build persisted in the main config, baked limits included. It is
		// loaded here, against the defaults and without a marker, so those
		// migrate on THIS start ("the first start rewrites vendors.yaml
		// without the stale limits" holds for this path too) instead of the
		// save below stamping a file that was never migrated.
		migrateSectionToExternal(mainConfigPath, configDir, "vendors")
		if v := loadVendorsFile(vendorsPath); v != nil {
			cfg.Vendors = DefaultConfig().Vendors
			cfg.Vendors = mergeVendors(cfg.Vendors, v, true)
			// mergeDefaultEndpoints (run before this, on the main section)
			// folded legacy standalone gateway vendors into ai-gateway; the
			// raw section carries them again, so fold once more (idempotent).
			mergeDefaultEndpoints(cfg, DefaultConfig())
			noteLimitMigration(DefaultConfig().Vendors, v, cfg.Vendors)
		}
	}

	if fileExists(imPath) {
		if im := loadIMFile(imPath); im != nil {

			cfg.IM = mergeIMExternal(cfg.IM, *im)
		}
	} else if hasMainSection(mainConfigPath, "im") {
		migrateSectionToExternal(mainConfigPath, configDir, "im")
	}

	if fileExists(mcpPath) {
		if servers := loadMCPServersFile(mcpPath); servers != nil {
			cfg.MCPServers = servers
		}
	} else if hasMainSection(mainConfigPath, "mcp_servers") {
		migrateSectionToExternal(mainConfigPath, configDir, "mcp_servers")
	}

	cfg.DeletedMCPServers = LoadMCPDeleted(configDir)
}

func saveExternalSections(cfg *Config, configDir string, vendors map[string]VendorConfig) error {
	var firstErr error
	if err := SaveVendors(configDir, vendors); err != nil {
		debug.Log("config", "failed to save vendors.yaml: %v", err)
		firstErr = err
	}
	if err := SaveIMConfig(configDir, &cfg.IM); err != nil {
		debug.Log("config", "failed to save im.yaml: %v", err)
		if firstErr == nil {
			firstErr = err
		}
	}
	if err := SaveMCPServers(configDir, cfg.MCPServers); err != nil {
		debug.Log("config", "failed to save mcp_servers.yaml: %v", err)
		if firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func SaveVendors(configDir string, vendors map[string]VendorConfig) error {
	path := VendorsPath(configDir)

	data, err := yaml.Marshal(vendors)
	if err != nil {
		return fmt.Errorf("marshaling vendors: %w", err)
	}
	raw := map[string]interface{}{}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("parsing vendors: %w", err)
	}

	defaults := DefaultConfig()
	defaultsData, _ := yaml.Marshal(defaults)
	defaultsRaw := map[string]interface{}{}
	yaml.Unmarshal(defaultsData, &defaultsRaw)
	if defaultVendors, ok := defaultsRaw["vendors"].(map[string]interface{}); ok {
		for vName, vVal := range raw {
			if defaultV, exists := defaultVendors[vName]; exists {
				if yamlEqual(vVal, defaultV) {
					delete(raw, vName)
				}
			}
		}
		if len(raw) == 0 {

			if fileExists(path) {
				os.Remove(path)
			}
			os.Remove(limitsMarkerPath(path))
			return nil
		}
	}

	if existingData, readErr := os.ReadFile(path); readErr == nil {
		existingRaw := map[string]interface{}{}
		if yaml.Unmarshal(existingData, &existingRaw) == nil {
			lookup := runtimeEnvLookup(nil)
			if restored, ok := restoreEnvRefs(existingRaw, raw, lookup).(map[string]interface{}); ok {
				raw = restored
			}
		}
	}
	out, err := yaml.Marshal(raw)
	if err != nil {
		return err
	}

	wrappedData, _ := yaml.Marshal(map[string]interface{}{"vendors": raw})
	compacted := compactArraysInYAML(wrappedData)

	out = stripFirstYAMLKey(compacted)
	if err := writeSecureConfigFile(path, out); err != nil {
		return err
	}
	syncLimitsMarker(configDir)
	return nil
}

// limitsMarkerPath is the sidecar of vendors.yaml that makes the baked-limits
// migration one-shot (#6290 follow-up). It holds the sha256 of the
// vendors.yaml a migration-aware build last WROTE (SaveVendors). A sidecar
// file rather than a key in vendors.yaml: an unknown top-level key with a
// non-vendor value breaks older builds' parsing of the file, so a downgrade
// would lose every vendor instead of re-baking.
func limitsMarkerPath(vendorsPath string) string { return vendorsPath + ".limits" }

func vendorsLimitsMigrated(vendorsPath string, data []byte) bool {
	marker, err := os.ReadFile(limitsMarkerPath(vendorsPath))
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(marker)) == vendorsLimitsHash(data)
}

// syncLimitsMarker re-derives the marker from the vendors.yaml ON DISK. Every
// writer of the file calls it once it is done, because a save is a chain
// (SaveVendors, then MigrateVendorsFilePlaintextAPIKeys moving plaintext
// keys out) and only the final bytes count. A missing file removes the
// marker.
func syncLimitsMarker(configDir string) {
	path := VendorsPath(configDir)
	data, err := os.ReadFile(path)
	if err != nil {
		os.Remove(limitsMarkerPath(path))
		return
	}
	marker := []byte(vendorsLimitsHash(data) + "\n")
	// An unchanged marker is left alone, like the vendors.yaml it mirrors:
	// rewriting it on every Save only bumped its mtime (see writeSecureConfigFile).
	if existing, readErr := os.ReadFile(limitsMarkerPath(path)); readErr == nil && bytes.Equal(existing, marker) {
		return
	}
	if err := os.WriteFile(limitsMarkerPath(path), marker, 0o600); err != nil {
		debug.Log("config", "failed to write limits marker: %v", err)
	}
}

func vendorsLimitsHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func SaveIMConfig(configDir string, im *IMConfig) error {
	path := IMPath(configDir)

	data, err := yaml.Marshal(im)
	if err != nil {
		return fmt.Errorf("marshaling im config: %w", err)
	}
	raw := map[string]interface{}{}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("parsing im config: %w", err)
	}
	cleanZeroYAMLValues(raw)
	if len(raw) == 0 {
		if fileExists(path) {
			os.Remove(path)
		}
		return nil
	}

	if existingData, readErr := os.ReadFile(path); readErr == nil {
		existingRaw := map[string]interface{}{}
		if yaml.Unmarshal(existingData, &existingRaw) == nil {
			lookup := runtimeEnvLookup(nil)
			if restored, ok := restoreEnvRefs(existingRaw, raw, lookup).(map[string]interface{}); ok {
				raw = restored
			}
		}
	}
	out, err := yaml.Marshal(raw)
	if err != nil {
		return err
	}
	if err := writeSecureConfigFile(path, out); err != nil {
		return err
	}
	if migrated, migrateErr := MigrateIMFilePlaintextAPIKeys(path, ""); migrateErr != nil {
		return fmt.Errorf("im.yaml saved, but migrating plaintext secrets out of %s failed (they remain readable on disk): %w", path, migrateErr)
	} else if len(migrated) > 0 {
		debug.Log("config", "SaveIMConfig: migrated %d plaintext secrets out of im.yaml", len(migrated))
	}
	return nil
}

func SaveMCPServers(configDir string, servers []MCPServerConfig) error {
	path := MCPServersPath(configDir)

	if len(servers) == 0 {
		if fileExists(path) {
			os.Remove(path)
		}
		return nil
	}

	type persistMCP struct {
		Name              string            `yaml:"name" json:"name"`
		Type              string            `yaml:"type,omitempty" json:"type,omitempty"`
		Command           string            `yaml:"command,omitempty" json:"command,omitempty"`
		Args              []string          `yaml:"args,omitempty" json:"args,omitempty"`
		Env               map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
		URL               string            `yaml:"url,omitempty" json:"url,omitempty"`
		Headers           map[string]string `yaml:"headers,omitempty" json:"headers,omitempty"`
		OAuthClientID     string            `yaml:"oauth_client_id,omitempty" json:"oauth_client_id,omitempty"`
		OAuthClientSecret string            `yaml:"oauth_client_secret,omitempty" json:"oauth_client_secret,omitempty"`
		ReadOnly          bool              `yaml:"read_only,omitempty" json:"read_only,omitempty"`
	}
	persist := make([]persistMCP, 0, len(servers))
	for _, s := range servers {
		persist = append(persist, persistMCP{
			Name:              s.Name,
			Type:              s.Type,
			Command:           s.Command,
			Args:              s.Args,
			Env:               s.Env,
			URL:               s.URL,
			Headers:           s.Headers,
			OAuthClientID:     s.OAuthClientID,
			OAuthClientSecret: s.OAuthClientSecret,
			ReadOnly:          s.ReadOnly,
		})
	}
	out, err := yaml.Marshal(persist)
	if err != nil {
		return fmt.Errorf("marshaling mcp servers: %w", err)
	}

	if existingData, readErr := os.ReadFile(path); readErr == nil {
		existingList := []interface{}{}
		if yaml.Unmarshal(existingData, &existingList) == nil {
			outList := []interface{}{}
			if yaml.Unmarshal(out, &outList) == nil {

				aligned := alignByName(existingList, outList)
				lookup := runtimeEnvLookup(nil)
				restored := restoreEnvRefs(aligned, outList, lookup)
				if re, rerr := yaml.Marshal(restored); rerr == nil {
					out = re
				}
			}
		}
	}
	if err := writeSecureConfigFile(path, out); err != nil {
		return err
	}
	if migrated, migrateErr := MigrateMCPServersFilePlaintextAPIKeys(path, ""); migrateErr != nil {
		return fmt.Errorf("mcp_servers.yaml saved, but migrating plaintext secrets out of %s failed (they remain readable on disk): %w", path, migrateErr)
	} else if len(migrated) > 0 {
		debug.Log("config", "SaveMCPServers: migrated %d plaintext secrets out of mcp_servers.yaml", len(migrated))
	}
	return nil
}

func alignByName(existing, out []interface{}) []interface{} {
	idxByName := map[string]int{}
	for i, el := range existing {
		m, ok := el.(map[string]interface{})
		if !ok {
			continue
		}
		name, _ := m["name"].(string)
		if name == "" {
			continue
		}
		if _, dup := idxByName[name]; !dup {
			idxByName[name] = i
		}
	}
	if len(idxByName) == 0 {
		return existing
	}
	used := map[int]bool{}
	aligned := make([]interface{}, 0, len(out))
	fallback := 0
	for _, el := range out {
		m, ok := el.(map[string]interface{})
		matched := false
		if ok {
			name, _ := m["name"].(string)
			if i, hit := idxByName[name]; hit && !used[i] {
				aligned = append(aligned, existing[i])
				used[i] = true
				matched = true
			}
		}
		if !matched {
			for fallback < len(existing) && used[fallback] {
				fallback++
			}
			if fallback < len(existing) {
				aligned = append(aligned, existing[fallback])
				used[fallback] = true
				fallback++
			}

		}
	}
	return aligned
}

func restoreEnvRefs(existing, out interface{}, lookup envLookupFunc) interface{} {
	switch ev := existing.(type) {
	case map[string]interface{}:
		if ov, ok := out.(map[string]interface{}); ok {
			for k, v := range ov {
				if evVal, present := ev[k]; present {
					ov[k] = restoreEnvRefs(evVal, v, lookup)
				}
			}
			return ov
		}
	case []interface{}:
		if ov, ok := out.([]interface{}); ok {
			for i := range ov {
				if i < len(ev) {
					ov[i] = restoreEnvRefs(ev[i], ov[i], lookup)
				}
			}
			return ov
		}
	case string:
		if outStr, ok := out.(string); ok && strings.Contains(ev, "${") {
			if ExpandEnvWithLookup(ev, lookup) == outStr {
				return ev
			}
		}
	}
	return out
}

func loadVendorsFile(path string) map[string]VendorConfig {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return parseVendorsData(data, path)
}

// parseVendorsData parses a vendors document the way every vendor source is
// parsed: env references expanded with the runtime lookup, then typed.
// source names the document in the debug log.
func parseVendorsData(data []byte, source string) map[string]VendorConfig {
	lookup := runtimeEnvLookup(nil)
	raw := map[string]interface{}{}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		debug.Log("config", "failed to parse %s: %v", source, err)
		return nil
	}
	expanded := ExpandEnvRecursiveWithLookup(raw, lookup)
	expandedData, _ := yaml.Marshal(expanded)

	var vendors map[string]VendorConfig
	if err := yaml.Unmarshal(expandedData, &vendors); err != nil {
		debug.Log("config", "failed to parse vendors from %s: %v", source, err)
		return nil
	}
	return vendors
}

// unionVendors returns the on-disk view of two vendor sources - the file's
// values on top of the section's - without mutating either (mergeVendors
// writes into its base), so the section migrates from its pristine form.
func unionVendors(section, file map[string]VendorConfig) map[string]VendorConfig {
	union := make(map[string]VendorConfig, len(section))
	for name, vc := range section {
		endpoints := make(map[string]EndpointConfig, len(vc.Endpoints))
		for epName, ep := range vc.Endpoints {
			endpoints[epName] = ep
		}
		vc.Endpoints = endpoints
		union[name] = vc
	}
	return mergeVendors(union, file, false)
}

// loadMainVendorsSection reads a vendors: section that is still in the main
// config (the location before the external files split) as typed vendors,
// nil when there is none. Read-only: it does not move the section.
func loadMainVendorsSection(mainConfigPath string) map[string]VendorConfig {
	raw, err := loadRawConfigMap(mainConfigPath)
	if err != nil {
		return nil
	}
	section, ok := raw["vendors"]
	if !ok {
		return nil
	}
	data, err := yaml.Marshal(section)
	if err != nil {
		return nil
	}
	return parseVendorsData(data, mainConfigPath+" (vendors: section)")
}

func loadIMFile(path string) *IMConfig {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	lookup := runtimeEnvLookup(nil)
	raw := map[string]interface{}{}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		debug.Log("config", "failed to parse %s: %v", path, err)
		return nil
	}
	expanded := ExpandEnvRecursiveWithLookup(raw, lookup)
	expandedData, _ := yaml.Marshal(expanded)

	var im IMConfig
	if err := yaml.Unmarshal(expandedData, &im); err != nil {
		debug.Log("config", "failed to parse im config from %s: %v", path, err)
		return nil
	}
	return &im
}

func loadMCPServersFile(path string) []MCPServerConfig {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	lookup := runtimeEnvLookup(nil)

	var rawList []map[string]interface{}
	if err := yaml.Unmarshal(data, &rawList); err != nil {
		debug.Log("config", "failed to parse mcp servers from %s: %v", path, err)
		return nil
	}
	for i, m := range rawList {
		rawList[i] = ExpandEnvRecursiveWithLookup(m, lookup)
	}
	expandedData, _ := yaml.Marshal(rawList)

	var servers []MCPServerConfig
	if err := yaml.Unmarshal(expandedData, &servers); err != nil {
		debug.Log("config", "failed to parse mcp servers from %s: %v", path, err)
		return nil
	}
	return servers
}

func LoadMCPServersPublic(path string) []MCPServerConfig {
	return loadMCPServersFile(path)
}

func mergeVendors(base, external map[string]VendorConfig, migrateLimits bool) map[string]VendorConfig {
	if external == nil {
		return base
	}
	if base == nil {
		base = make(map[string]VendorConfig)
	}
	for name, ext := range external {
		cur, exists := base[name]
		if !exists {
			base[name] = ext
			continue
		}

		if ext.DisplayName != "" {
			cur.DisplayName = ext.DisplayName
		}
		if ext.APIKey != "" {
			cur.APIKey = ext.APIKey
		}

		if cur.Endpoints == nil {
			cur.Endpoints = make(map[string]EndpointConfig)
		}
		for epName, extEP := range ext.Endpoints {
			curEP, epExists := cur.Endpoints[epName]
			if !epExists {
				cur.Endpoints[epName] = extEP
				continue
			}
			cur.Endpoints[epName] = mergeEndpointConfig(curEP, extEP, migrateLimits)
		}
		base[name] = cur
	}
	return base
}

func mergeEndpointConfig(base, ext EndpointConfig, migrateLimits bool) EndpointConfig {
	builtinDefaultModel := base.DefaultModel // the built-in default, before the ext overrides below
	if ext.DisplayName != "" {
		base.DisplayName = ext.DisplayName
	}
	if ext.Protocol != "" {
		base.Protocol = ext.Protocol
	}
	if ext.BaseURL != "" {
		base.BaseURL = ext.BaseURL
	}
	if ext.AuthType != "" {
		base.AuthType = ext.AuthType
	}
	if ext.APIKey != "" {
		base.APIKey = ext.APIKey
	}
	if ext.DefaultModel != "" {
		base.DefaultModel = ext.DefaultModel
	}
	if ext.SelectedModel != "" {
		base.SelectedModel = ext.SelectedModel
	}
	// #6290 follow-up: builds before the per-model precedence fix baked the
	// DEFAULT model's inferred limits into every built-in endpoint, and Save()
	// wrote them to vendors.yaml as soon as a vendor differed from its default
	// (e.g. an API key had been set in /connect). Those persisted values would
	// now pass for explicit user limits and keep every model on the endpoint
	// pinned to the default model's numbers (zai glm-5.3-flash stayed 128K).
	// Built-in endpoints are automatic since #6290, so - on a load that
	// migrates (see limitsMarkerPath) - a persisted value that equals what
	// such a build baked for this endpoint's default model is a stale bake,
	// not a user limit: it is dropped and the endpoint returns to per-model
	// resolution. The bake is tried against BOTH default models, the one on
	// disk (a hand-edited default_model) and the built-in one. The generic
	// bake PAIR (an endpoint without a default model: the table defaults
	// 128000 / 16384, what an older table reported for many models) is
	// recognised whatever the default model; a pair that only partly matches
	// is the user's. Defaults that pin a real ceiling (DevEco) and custom
	// endpoints are never touched, and the loader names what was dropped and
	// what stays (noteLimitMigration).
	dropCW, dropMT := false, false
	if migrateLimits && base.ContextWindow == 0 && base.MaxTokens == 0 {
		bakeProto := ext.Protocol
		if bakeProto == "" {
			bakeProto = base.Protocol
		}
		for _, bakeModel := range []string{ext.DefaultModel, builtinDefaultModel} {
			if bakeModel == "" {
				continue
			}
			if ext.ContextWindow == inferContextWindow(bakeModel, bakeProto) {
				dropCW = true
			}
			if ext.MaxTokens == inferMaxOutputTokens(bakeModel, bakeProto) {
				dropMT = true
			}
		}
		if ext.ContextWindow == defaultContextWindow && ext.MaxTokens == defaultMaxOutputTokens {
			dropCW, dropMT = true, true
		}
	}
	if ext.ContextWindow > 0 && !dropCW {
		base.ContextWindow = ext.ContextWindow
	}
	if ext.MaxTokens > 0 && !dropMT {
		base.MaxTokens = ext.MaxTokens
	}
	if len(ext.Models) > 0 {
		base.Models = ext.Models
	}
	if len(ext.Tags) > 0 {
		base.Tags = ext.Tags
	}
	// Per-model limits merge per model (MergeModelLimitRows): a user row
	// overrides the built-in row for that model and the rest of the built-in
	// table stays (DevEco publishes one); an empty table is a no-op.
	base.ModelLimits = MergeModelLimitRows(base.ModelLimits, ext.ModelLimits, base.ModelLimits)
	copyRemainingEndpointFields(&base, ext)
	return base
}

// endpointFieldsSetAbove are the EndpointConfig fields mergeEndpointConfig
// decides itself (explicitly, or with the baked-limits migration).
var endpointFieldsSetAbove = map[string]bool{
	"DisplayName": true, "Protocol": true, "BaseURL": true, "AuthType": true,
	"APIKey": true, "DefaultModel": true, "SelectedModel": true,
	"ContextWindow": true, "MaxTokens": true, "Models": true, "Tags": true,
	"ModelLimits": true,
}

// copyRemainingEndpointFields carries every OTHER set field of ext over to
// base, so an override on a built-in endpoint (tool_choice, reasoning_effort,
// request_timeout, model_limits, ...) survives in vendors.yaml exactly as it
// survived in the main config's vendors section. Before this, such a field was
// kept only until the section had moved to vendors.yaml, then dropped on the
// next load. Field by field, non-zero wins; a zero ext field leaves the
// default. New EndpointConfig fields are covered automatically.
func copyRemainingEndpointFields(base *EndpointConfig, ext EndpointConfig) {
	b, e := reflect.ValueOf(base).Elem(), reflect.ValueOf(ext)
	t := b.Type()
	for i := 0; i < t.NumField(); i++ {
		if endpointFieldsSetAbove[t.Field(i).Name] || !e.Field(i).CanInterface() {
			continue
		}
		if !e.Field(i).IsZero() {
			b.Field(i).Set(e.Field(i))
		}
	}
}

func mergeIMExternal(base, ext IMConfig) IMConfig {
	if ext.ActiveSessionPolicy != "" {
		base.ActiveSessionPolicy = ext.ActiveSessionPolicy
	}
	if ext.RequireLocalSession != nil {
		base.RequireLocalSession = ext.RequireLocalSession
	}
	if ext.OutputMode != "" {
		base.OutputMode = ext.OutputMode
	}
	if ext.Enabled {
		base.Enabled = ext.Enabled
	}
	base.Streaming = mergeIMStreamingConfig(base.Streaming, ext.Streaming)
	base.STT = mergeIMSTTConfig(base.STT, ext.STT)
	if ext.Adapters != nil {
		if base.Adapters == nil {
			base.Adapters = make(map[string]IMAdapterConfig)
		}
		for name, extA := range ext.Adapters {
			cur, exists := base.Adapters[name]
			if !exists {
				base.Adapters[name] = extA
				continue
			}
			base.Adapters[name] = mergeIMAdapterConfig(cur, extA)
		}
	}
	return base
}

func mergeIMStreamingConfig(base, ext IMStreamingConfig) IMStreamingConfig {
	if ext.Enabled {
		base.Enabled = ext.Enabled
	}
	if ext.Transport != "" {
		base.Transport = ext.Transport
	}
	if ext.EditIntervalSec > 0 {
		base.EditIntervalSec = ext.EditIntervalSec
	}
	if ext.BufferThreshold > 0 {
		base.BufferThreshold = ext.BufferThreshold
	}
	if ext.Cursor != "" {
		base.Cursor = ext.Cursor
	}
	return base
}

func mergeIMSTTConfig(base, ext IMSTTConfig) IMSTTConfig {
	if ext.Provider != "" {
		base.Provider = ext.Provider
	}
	if ext.BaseURL != "" {
		base.BaseURL = ext.BaseURL
	}
	if ext.APIKey != "" {
		base.APIKey = ext.APIKey
	}
	if ext.Model != "" {
		base.Model = ext.Model
	}
	if ext.LocalModel != "" {
		base.LocalModel = ext.LocalModel
	}
	return base
}

func mergeIMAdapterConfig(base, ext IMAdapterConfig) IMAdapterConfig {
	if ext.Enabled {
		base.Enabled = ext.Enabled
	}
	if ext.Platform != "" {
		base.Platform = ext.Platform
	}
	if ext.Transport != "" {
		base.Transport = ext.Transport
	}
	if ext.Command != "" {
		base.Command = ext.Command
	}
	if len(ext.Args) > 0 {
		base.Args = ext.Args
	}
	if ext.Env != nil {
		if base.Env == nil {
			base.Env = make(map[string]string)
		}
		for k, v := range ext.Env {
			base.Env[k] = v
		}
	}
	if len(ext.AllowFrom) > 0 {
		base.AllowFrom = ext.AllowFrom
	}
	if ext.OutputMode != "" {
		base.OutputMode = ext.OutputMode
	}
	if len(ext.Targets) > 0 {
		base.Targets = ext.Targets
	}
	if ext.Extra != nil {
		if base.Extra == nil {
			base.Extra = make(map[string]interface{})
		}
		for k, v := range ext.Extra {
			base.Extra[k] = v
		}
	}
	return base
}

func migrateSectionToExternal(mainConfigPath, configDir, section string) {

	unlock := lockConfigFile(mainConfigPath)
	defer unlock()

	data, err := os.ReadFile(mainConfigPath)
	if err != nil {
		return
	}
	raw := map[string]interface{}{}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return
	}

	sectionData, exists := raw[section]
	if !exists {
		return
	}

	var extPath string
	var outData []byte

	switch section {
	case "vendors":
		extPath = VendorsPath(configDir)

		if vMap, ok := sectionData.(map[string]interface{}); ok {
			defaults := DefaultConfig()
			defaultsData, _ := yaml.Marshal(defaults)
			defaultsRaw := map[string]interface{}{}
			yaml.Unmarshal(defaultsData, &defaultsRaw)
			if defaultVendors, ok := defaultsRaw["vendors"].(map[string]interface{}); ok {
				for vName, vVal := range vMap {
					if defaultV, exists := defaultVendors[vName]; exists {
						if yamlEqual(vVal, defaultV) {
							delete(vMap, vName)
						}
					}
				}
				if len(vMap) == 0 {

					delete(raw, section)
					rewriteYAML(mainConfigPath, raw)
					return
				}
			}
			sectionData = vMap
		}
		out, err := yaml.Marshal(sectionData)
		if err != nil {
			return
		}
		_ = out

		wrappedData, _ := yaml.Marshal(map[string]interface{}{"vendors": sectionData})
		compacted := compactArraysInYAML(wrappedData)
		outData = stripFirstYAMLKey(compacted)
	case "im":
		extPath = IMPath(configDir)
		out, err := yaml.Marshal(sectionData)
		if err != nil {
			return
		}
		outData = out
	case "mcp_servers":
		extPath = MCPServersPath(configDir)
		out, err := yaml.Marshal(sectionData)
		if err != nil {
			return
		}
		outData = out
	default:
		return
	}

	if err := writeSecureConfigFile(extPath, outData); err != nil {
		debug.Log("config", "failed to write %s during migration: %v", extPath, err)
		return
	}

	delete(raw, section)
	if err := rewriteYAML(mainConfigPath, raw); err != nil {
		debug.Log("config", "failed to clean main config after migrating %s: %v", section, err)
	}
	debug.Log("config", "migrated %s from main config to %s", section, extPath)
}

func hasMainSection(mainConfigPath, section string) bool {
	data, err := os.ReadFile(mainConfigPath)
	if err != nil {
		return false
	}
	raw := map[string]interface{}{}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return false
	}
	_, exists := raw[section]
	return exists
}

func stripFirstYAMLKey(data []byte) []byte {
	lines := strings.Split(string(data), "\n")
	if len(lines) == 0 {
		return data
	}

	keyIdx := -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		keyIdx = i
		break
	}
	if keyIdx < 0 {
		return data
	}

	if !strings.HasSuffix(strings.TrimSpace(lines[keyIdx]), ":") {
		return data
	}

	result := make([]string, 0, len(lines))
	result = append(result, lines[:keyIdx]...)
	for i := keyIdx + 1; i < len(lines); i++ {
		line := lines[i]

		if strings.HasPrefix(line, "    ") {
			result = append(result, line[4:])
		} else if strings.HasPrefix(line, "\t\t\t\t") {
			result = append(result, line[4:])
		} else {
			result = append(result, line)
		}
	}
	return []byte(strings.Join(result, "\n"))
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
