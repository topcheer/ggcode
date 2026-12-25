package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"

	"gopkg.in/yaml.v3"

	"github.com/topcheer/ggcode/internal/secretfield"
	"github.com/topcheer/ggcode/internal/util"
)

type APIKeyFinding struct {
	Vendor   string
	Endpoint string
	Section  string
	KeyPath  string
	EnvVar   string
}

var envReferencePattern = regexp.MustCompile(`^\$\{([A-Za-z_][A-Za-z0-9_]*)\}$`)

var preferredVendorAPIKeyEnvVars = map[string]string{
	"aliyun":      "DASHSCOPE_API_KEY",
	"aihubmix":    "AIHUBMIX_API_KEY",
	"anthropic":   "ANTHROPIC_API_KEY",
	"ark":         "ARK_API_KEY",
	"deepseek":    "DEEPSEEK_API_KEY",
	"gemini":      "GEMINI_API_KEY",
	"getgoapi":    "GETGOAPI_API_KEY",
	"google":      "GEMINI_API_KEY",
	"groq":        "GROQ_API_KEY",
	"kimi":        "KIMI_API_KEY",
	"minimax":     "MINIMAX_API_KEY",
	"mistral":     "MISTRAL_API_KEY",
	"moonshot":    "MOONSHOT_API_KEY",
	"novita":      "NOVITA_API_KEY",
	"openai":      "OPENAI_API_KEY",
	"openrouter":  "OPENROUTER_API_KEY",
	"perplexity":  "PERPLEXITY_API_KEY",
	"poe":         "POE_API_KEY",
	"requesty":    "REQUESTY_API_KEY",
	"together":    "TOGETHER_API_KEY",
	"vercel":      "VERCEL_AI_GATEWAY_API_KEY",
	"xiaomi-mimo": "XIAOMI_MIMO_API_KEY",
	"zai":         "ZAI_API_KEY",
}

func DetectPlaintextAPIKeys(path string) ([]APIKeyFinding, error) {
	raw, err := loadRawConfigMap(path)
	if err != nil {
		return nil, err
	}
	return detectPlaintextAPIKeysFromRaw(raw), nil
}

func loadRawConfigMap(path string) (map[string]interface{}, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]interface{}{}, nil
		}
		return nil, fmt.Errorf("reading config %s: %w", path, err)
	}
	raw := map[string]interface{}{}
	if len(data) == 0 {
		return raw, nil
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parsing config %s: %w", path, err)
	}
	return raw, nil
}

func detectPlaintextAPIKeysFromRaw(raw map[string]interface{}) []APIKeyFinding {
	vendors, _ := raw["vendors"].(map[string]interface{})
	findings := make([]APIKeyFinding, 0)
	for vendorID, vendorValue := range vendors {
		vendorMap, ok := vendorValue.(map[string]interface{})
		if !ok {
			continue
		}
		if value, ok := stringValue(vendorMap["api_key"]); ok && isPlaintextAPIKeyValue(value) {
			findings = append(findings, APIKeyFinding{
				Vendor:  vendorID,
				Section: "vendor",
				EnvVar:  preferredVendorAPIKeyEnvVar(vendorID),
			})
		}
		endpoints, _ := vendorMap["endpoints"].(map[string]interface{})
		for endpointID, endpointValue := range endpoints {
			endpointMap, ok := endpointValue.(map[string]interface{})
			if !ok {
				continue
			}
			if value, ok := stringValue(endpointMap["api_key"]); ok && isPlaintextAPIKeyValue(value) {
				findings = append(findings, APIKeyFinding{
					Vendor:   vendorID,
					Endpoint: endpointID,
					Section:  "vendor",
					EnvVar:   preferredEndpointAPIKeyEnvVar(vendorID, endpointID),
				})
			}
		}
	}

	im, _ := raw["im"].(map[string]interface{})
	adapters, _ := im["adapters"].(map[string]interface{})
	for adapterName, adapterValue := range adapters {
		adapterMap, ok := adapterValue.(map[string]interface{})
		if !ok {
			continue
		}
		extra, _ := adapterMap["extra"].(map[string]interface{})
		for key, val := range extra {
			s, ok := val.(string)
			if !ok || !isPlaintextAPIKeyValue(s) {
				continue
			}
			if !looksLikeSecretField(key) {
				continue
			}
			keyPath := "im.adapters." + adapterName + ".extra." + key
			envVar := secretFieldEnvVar(adapterName, key)
			findings = append(findings, APIKeyFinding{
				Section: "im",
				KeyPath: keyPath,
				EnvVar:  envVar,
			})
		}
	}

	mcpServers, _ := raw["mcp_servers"].([]interface{})
	for i, srvVal := range mcpServers {
		srv, ok := srvVal.(map[string]interface{})
		if !ok {
			continue
		}
		srvName, _ := srv["name"].(string)
		if srvName == "" {
			srvName = fmt.Sprintf("mcp_%d", i)
		}

		env, _ := srv["env"].(map[string]interface{})
		for key, val := range env {
			s, ok := val.(string)
			if !ok || !isPlaintextAPIKeyValue(s) {
				continue
			}
			keyPath := fmt.Sprintf("mcp_servers[%s].env.%s", srvName, key)
			envVar := mcpEnvVar(srvName, key)
			findings = append(findings, APIKeyFinding{
				Section: "mcp_env",
				KeyPath: keyPath,
				EnvVar:  envVar,
			})
		}

		headers, _ := srv["headers"].(map[string]interface{})
		for key, val := range headers {
			s, ok := val.(string)
			if !ok || !isPlaintextAPIKeyValue(s) {
				continue
			}
			keyPath := fmt.Sprintf("mcp_servers[%s].headers.%s", srvName, key)
			envVar := mcpHeaderEnvVar(srvName, key)
			findings = append(findings, APIKeyFinding{
				Section: "mcp_headers",
				KeyPath: keyPath,
				EnvVar:  envVar,
			})
		}
	}

	sort.Slice(findings, func(i, j int) bool {
		return findings[i].KeyPath < findings[j].KeyPath
	})
	return findings
}

func looksLikeSecretField(key string) bool {

	return secretfield.LooksLikeSecretField(key)
}

func secretFieldEnvVar(adapterName, key string) string {
	return "GGCODE_IM_" + sanitizeEnvVarSegment(adapterName) + "_" + sanitizeEnvVarSegment(key)
}

func mcpEnvVar(srvName, key string) string {
	return "GGCODE_MCP_" + sanitizeEnvVarSegment(srvName) + "_" + sanitizeEnvVarSegment(key)
}

func mcpHeaderEnvVar(srvName, key string) string {
	return "GGCODE_MCP_" + sanitizeEnvVarSegment(srvName) + "_HEADER_" + sanitizeEnvVarSegment(key)
}

func preferredVendorAPIKeyEnvVar(vendor string) string {
	if envVar, ok := preferredVendorAPIKeyEnvVars[strings.ToLower(strings.TrimSpace(vendor))]; ok {
		return envVar
	}
	return sanitizeEnvVarSegment(vendor) + "_API_KEY"
}

func PreferredVendorAPIKeyEnvVar(vendor string) string {
	return preferredVendorAPIKeyEnvVar(vendor)
}

func preferredEndpointAPIKeyEnvVar(vendor, endpoint string) string {
	return sanitizeEnvVarSegment(vendor) + "_" + sanitizeEnvVarSegment(endpoint) + "_API_KEY"
}

func PreferredEndpointAPIKeyEnvVar(vendor, endpoint string) string {
	return preferredEndpointAPIKeyEnvVar(vendor, endpoint)
}

func apiKeyEnvVarForValue(vendor, endpoint, value string) string {
	if envVar, ok := envReferenceVarName(value); ok {
		return envVar
	}
	if strings.TrimSpace(endpoint) != "" {
		return preferredEndpointAPIKeyEnvVar(vendor, endpoint)
	}
	return preferredVendorAPIKeyEnvVar(vendor)
}

func PreferredAPIKeyEnvVar(vendor, endpoint string, vendorAPIKey, endpointAPIKey string) string {
	if strings.TrimSpace(endpointAPIKey) != "" {
		return apiKeyEnvVarForValue(vendor, endpoint, endpointAPIKey)
	}
	if strings.TrimSpace(vendorAPIKey) != "" {
		return apiKeyEnvVarForValue(vendor, "", vendorAPIKey)
	}
	return preferredVendorAPIKeyEnvVar(vendor)
}

func envReferenceVarName(value string) (string, bool) {
	matches := envReferencePattern.FindStringSubmatch(strings.TrimSpace(value))
	if len(matches) != 2 {
		return "", false
	}
	return matches[1], true
}

func isPlaintextAPIKeyValue(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	if _, ok := envReferenceVarName(value); ok {
		return false
	}
	// A value with an embedded reference ("Bearer ${TOKEN}") is not a
	// plaintext secret either. Migrating it would only move the unexpanded
	// reference text into keys.env and break its expansion (#3533); the
	// reference itself already keeps the secret off disk.
	if strings.Contains(value, "${") {
		return false
	}
	return true
}

func stringValue(value interface{}) (string, bool) {
	s, ok := value.(string)
	return s, ok
}

func sanitizeEnvVarSegment(value string) string {
	value = strings.TrimSpace(strings.ToUpper(value))
	if value == "" {
		return "GGCODE"
	}
	var b strings.Builder
	lastUnderscore := false
	for _, r := range value {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastUnderscore = false
			continue
		}
		if lastUnderscore {
			continue
		}
		b.WriteByte('_')
		lastUnderscore = true
	}
	result := strings.Trim(b.String(), "_")
	if result == "" {
		return "GGCODE"
	}
	return result
}

type plaintextAPIKeyWarningState struct {
	IgnoredConfigPaths []string `json:"ignored_config_paths"`
}

func MigratePlaintextAPIKeys(path string) ([]APIKeyFinding, error) {
	return migratePlaintextAPIKeysTo(path, "", "")
}

func MigrateInstancePlaintextAPIKeys(path, instanceHash string) ([]APIKeyFinding, error) {
	prefix := "GGCODE_I_" + instanceHash + "_"
	return migratePlaintextAPIKeysTo(path, prefix, filepath.Join(filepath.Dir(path), "keys.env"))
}

func migratePlaintextAPIKeysTo(path, envPrefix, keysPath string) ([]APIKeyFinding, error) {
	raw, err := loadRawConfigMap(path)
	if err != nil {
		return nil, err
	}
	if raw == nil || len(raw) == 0 {
		return nil, nil
	}

	findings := detectPlaintextAPIKeysFromRaw(raw)
	if len(findings) == 0 {
		return nil, nil
	}

	if envPrefix != "" {
		for i := range findings {
			findings[i].EnvVar = envPrefix + findings[i].EnvVar
		}
	}

	envEntries := make(map[string]string)

	for _, f := range findings {
		switch f.Section {
		case "vendor":
			migrateVendorFinding(raw, f, envEntries)
		case "im":
			migrateIMFinding(raw, f, envEntries)
		case "mcp_env", "mcp_headers":
			migrateMCPFinding(raw, f, envEntries)
		}
	}

	if keysPath == "" {
		keysPath = KeysEnvPath()
	}

	if err := writeKeysEnvTo(envEntries, keysPath); err != nil {
		return nil, fmt.Errorf("writing keys.env: %w", err)
	}

	updated, err := yaml.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("marshaling migrated config: %w", err)
	}
	if err := writeSecureConfigFile(path, updated); err != nil {
		return nil, fmt.Errorf("writing migrated config %s: %w", path, err)
	}

	return findings, nil
}

func KeysEnvPath() string {
	if keysEnvPathOverride != "" {
		return keysEnvPathOverride
	}
	return filepath.Join(ConfigDir(), "keys.env")
}

var keysEnvPathOverride string

func LoadKeysEnv() error {

	return loadKeysEnvInto(func(key, val string) error {
		util.RegisterSecretEnv(key)
		return os.Setenv(key, val)
	}, KeysEnvPath())
}

var instanceKeysEnvPointer atomic.Pointer[map[string]string]

func LoadInstanceKeysEnv(instanceDir string) error {
	if instanceDir == "" {
		return nil
	}
	m := map[string]string{}
	if err := loadKeysEnvInto(func(key, val string) error {

		m[key] = val
		return nil
	}, filepath.Join(instanceDir, "keys.env")); err != nil {
		return err
	}

	instanceKeysEnvPointer.Store(&m)
	return nil
}

func loadKeysEnvInto(setenv func(string, string) error, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("reading keys.env: %w", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		name, value, ok := parseEnvAssignment(line)
		if !ok {
			continue
		}

		if v, exists := os.LookupEnv(name); exists && v != "" {
			continue
		}
		_ = setenv(name, value)
	}
	return nil
}

func writeKeysEnv(newEntries map[string]string) error {
	return writeKeysEnvTo(newEntries, KeysEnvPath())
}

func removeKeysEnv(names []string) error {
	if len(names) == 0 {
		return nil
	}
	path := KeysEnvPath()
	unlock := lockConfigFile(path)
	defer unlock()

	del := make(map[string]bool, len(names))
	for _, n := range names {
		del[n] = true
	}

	existing := make(map[string]string)
	if data, err := os.ReadFile(path); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			name, value, ok := parseEnvAssignment(line)
			if ok {
				existing[name] = value
			}
		}
	}
	changed := false
	for _, n := range names {
		if _, ok := existing[n]; ok {
			delete(existing, n)
			changed = true
		}
	}
	if !changed {
		return nil
	}

	keys := make([]string, 0, len(existing))
	for k := range existing {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	b.WriteString("# Managed by ggcode — DO NOT EDIT manually.\n")
	b.WriteString("# Use ggcode config to change API keys.\n")
	for _, k := range keys {
		fmt.Fprintf(&b, "export %s='%s'\n", k, existing[k])
	}

	if err := os.MkdirAll(filepath.Dir(path), secureConfigDirMode); err != nil {
		return err
	}

	if err := util.AtomicWriteFile(path, []byte(b.String()), secureConfigFileMode); err != nil {
		return fmt.Errorf("writing keys.env: %w", err)
	}
	return nil
}

func writeKeysEnvTo(newEntries map[string]string, path string) error {

	unlock := lockConfigFile(path)
	defer unlock()

	existing := make(map[string]string)
	if data, err := os.ReadFile(path); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			name, value, ok := parseEnvAssignment(line)
			if ok {
				existing[name] = value
			}
		}
	}

	// Secret precedence - the single rule both the migration sites
	// (migrate{Vendor,IM,MCP}Finding) and the expansion path (loadRuntimeEnv)
	// follow: a plaintext value found in YAML is the user's most explicit,
	// latest choice, so it REPLACES a stale keys.env entry of the same name
	// (yaml plaintext > old keys.env value). After the migration the YAML only
	// holds ${VAR} and expansion resolves it with the usual precedence
	// process env > keys.env > shell rc, which is why the migration also sets
	// the variable in the current process: the key that takes effect is the
	// migrated one, before and after a restart, never the stale keys.env one.
	for k, v := range newEntries {
		existing[k] = v
	}

	keys := make([]string, 0, len(existing))
	for k := range existing {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	b.WriteString("# Managed by ggcode — DO NOT EDIT manually.\n")
	b.WriteString("# Use ggcode config to change API keys.\n")
	for _, k := range keys {

		fmt.Fprintf(&b, "export %s='%s'\n", k, existing[k])
	}

	if err := os.MkdirAll(filepath.Dir(path), secureConfigDirMode); err != nil {
		return fmt.Errorf("creating config directory: %w", err)
	}

	if err := util.AtomicWriteFile(path, []byte(b.String()), 0600); err != nil {
		return fmt.Errorf("writing keys.env: %w", err)
	}
	return nil
}

func MigrateVendorsFilePlaintextAPIKeys(vendorsPath, keysPath string) ([]APIKeyFinding, error) {
	raw, err := loadRawConfigMap(vendorsPath)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil
	}

	wrapped := map[string]interface{}{"vendors": raw}
	findings := detectPlaintextAPIKeysFromRaw(wrapped)
	if len(findings) == 0 {
		return nil, nil
	}

	envEntries := make(map[string]string)
	for _, f := range findings {
		if f.Section != "vendor" {
			continue
		}
		migrateVendorFinding(wrapped, f, envEntries)
	}
	if len(envEntries) == 0 {
		return nil, nil
	}

	if keysPath == "" {
		keysPath = KeysEnvPath()
	}
	if err := writeKeysEnvTo(envEntries, keysPath); err != nil {
		return nil, fmt.Errorf("writing keys.env: %w", err)
	}

	migrated, ok := wrapped["vendors"].(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("vendors section missing after migration: %s", vendorsPath)
	}
	updated, err := yaml.Marshal(migrated)
	if err != nil {
		return nil, fmt.Errorf("marshaling migrated vendors.yaml: %w", err)
	}
	if err := writeSecureConfigFile(vendorsPath, updated); err != nil {
		return nil, fmt.Errorf("writing migrated vendors.yaml %s: %w", vendorsPath, err)
	}
	syncLimitsMarker(filepath.Dir(vendorsPath)) // the baked-limits marker tracks the final bytes
	return findings, nil
}

// MigrateIMFilePlaintextAPIKeys moves plaintext IM adapter secrets out of
// im.yaml into keys.env. The file holds exactly the shape the main config
// used to inline under "im" (loadExternalSections splits it off), so
// detection and rewriting reuse the main-config path by wrapping the file
// under its section key. Without this, an adapter secret added after the
// split (e.g. appsecret in extra) stayed in plaintext forever: the main
// yaml no longer carries the section, so MigratePlaintextAPIKeys never saw it.
func MigrateIMFilePlaintextAPIKeys(imPath, keysPath string) ([]APIKeyFinding, error) {
	return migrateExternalFilePlaintextAPIKeys(imPath, keysPath, "im")
}

// MigrateMCPServersFilePlaintextAPIKeys is MigrateIMFilePlaintextAPIKeys for
// mcp_servers.yaml (section "mcp_servers": a top-level list of servers whose
// env and headers values are migrated, e.g. an Authorization header added
// through `ggcode mcp add`).
func MigrateMCPServersFilePlaintextAPIKeys(mcpPath, keysPath string) ([]APIKeyFinding, error) {
	return migrateExternalFilePlaintextAPIKeys(mcpPath, keysPath, "mcp_servers")
}

func migrateExternalFilePlaintextAPIKeys(path, keysPath, section string) ([]APIKeyFinding, error) {
	raw, err := loadRawYAMLValue(path)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, nil
	}

	wrapped := map[string]interface{}{section: raw}
	findings := detectPlaintextAPIKeysFromRaw(wrapped)
	if len(findings) == 0 {
		return nil, nil
	}

	envEntries := make(map[string]string)
	for _, f := range findings {
		switch f.Section {
		case "im":
			migrateIMFinding(wrapped, f, envEntries)
		case "mcp_env", "mcp_headers":
			migrateMCPFinding(wrapped, f, envEntries)
		}
	}
	if len(envEntries) == 0 {
		return nil, nil
	}

	if keysPath == "" {
		keysPath = KeysEnvPath()
	}
	if err := writeKeysEnvTo(envEntries, keysPath); err != nil {
		return nil, fmt.Errorf("writing keys.env: %w", err)
	}

	updated, err := yaml.Marshal(wrapped[section])
	if err != nil {
		return nil, fmt.Errorf("marshaling migrated %s: %w", path, err)
	}
	if err := writeSecureConfigFile(path, updated); err != nil {
		return nil, fmt.Errorf("writing migrated %s: %w", path, err)
	}
	return findings, nil
}

// loadRawYAMLValue reads a YAML file into its generic value (map or list, as
// yaml.v3 decodes it); a missing or empty file yields nil.
func loadRawYAMLValue(path string) (interface{}, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading config %s: %w", path, err)
	}
	if len(data) == 0 {
		return nil, nil
	}
	var v interface{}
	if err := yaml.Unmarshal(data, &v); err != nil {
		return nil, fmt.Errorf("parsing config %s: %w", path, err)
	}
	return v, nil
}

func migrateVendorFinding(raw map[string]interface{}, f APIKeyFinding, envEntries map[string]string) {
	vendors, ok := raw["vendors"].(map[string]interface{})
	if !ok {
		return
	}
	vendorMap, ok := vendors[f.Vendor].(map[string]interface{})
	if !ok {
		return
	}
	if f.Endpoint == "" {
		value, ok := stringValue(vendorMap["api_key"])
		if !ok || !isPlaintextAPIKeyValue(value) {
			return
		}
		util.RegisterSecretEnv(f.EnvVar)
		os.Setenv(f.EnvVar, value)
		envEntries[f.EnvVar] = value
		vendorMap["api_key"] = "${" + f.EnvVar + "}"
	} else {
		endpoints, _ := vendorMap["endpoints"].(map[string]interface{})
		epMap, ok := endpoints[f.Endpoint].(map[string]interface{})
		if !ok {
			return
		}
		value, ok := stringValue(epMap["api_key"])
		if !ok || !isPlaintextAPIKeyValue(value) {
			return
		}
		util.RegisterSecretEnv(f.EnvVar)
		os.Setenv(f.EnvVar, value)
		envEntries[f.EnvVar] = value
		epMap["api_key"] = "${" + f.EnvVar + "}"
		endpoints[f.Endpoint] = epMap
	}
	vendors[f.Vendor] = vendorMap
}

func migrateIMFinding(raw map[string]interface{}, f APIKeyFinding, envEntries map[string]string) {
	im, _ := raw["im"].(map[string]interface{})
	adapters, _ := im["adapters"].(map[string]interface{})

	parts := strings.SplitN(f.KeyPath, ".", 5)
	if len(parts) < 5 {
		return
	}
	adapterName := parts[2]
	keyName := parts[4]
	adapterMap, ok := adapters[adapterName].(map[string]interface{})
	if !ok {
		return
	}
	extra, _ := adapterMap["extra"].(map[string]interface{})
	value, ok := stringValue(extra[keyName])
	if !ok || !isPlaintextAPIKeyValue(value) {
		return
	}
	util.RegisterSecretEnv(f.EnvVar)
	os.Setenv(f.EnvVar, value)
	envEntries[f.EnvVar] = value
	extra[keyName] = "${" + f.EnvVar + "}"
	adapterMap["extra"] = extra
	adapters[adapterName] = adapterMap
}

func migrateMCPFinding(raw map[string]interface{}, f APIKeyFinding, envEntries map[string]string) {
	mcpServers, _ := raw["mcp_servers"].([]interface{})

	start := strings.Index(f.KeyPath, "[")
	end := strings.Index(f.KeyPath, "]")
	if start < 0 || end < 0 || end <= start+1 {
		return
	}
	srvName := f.KeyPath[start+1 : end]

	isHeader := strings.Contains(f.KeyPath, ".headers.")
	var keyName string
	if isHeader {
		parts := strings.SplitN(f.KeyPath, ".headers.", 2)
		if len(parts) < 2 {
			return
		}
		keyName = parts[1]
	} else {
		parts := strings.SplitN(f.KeyPath, ".env.", 2)
		if len(parts) < 2 {
			return
		}
		keyName = parts[1]
	}

	for i, srvVal := range mcpServers {
		srv, ok := srvVal.(map[string]interface{})
		if !ok {
			continue
		}
		name, _ := srv["name"].(string)

		resolved := name
		if resolved == "" {
			resolved = fmt.Sprintf("mcp_%d", i)
		}
		if resolved != srvName {
			continue
		}
		if isHeader {
			headers, _ := srv["headers"].(map[string]interface{})
			value, ok := stringValue(headers[keyName])
			if !ok || !isPlaintextAPIKeyValue(value) {

				continue
			}
			util.RegisterSecretEnv(f.EnvVar)
			os.Setenv(f.EnvVar, value)
			envEntries[f.EnvVar] = value
			headers[keyName] = "${" + f.EnvVar + "}"
			srv["headers"] = headers
		} else {
			env, _ := srv["env"].(map[string]interface{})
			value, ok := stringValue(env[keyName])
			if !ok || !isPlaintextAPIKeyValue(value) {
				continue
			}
			util.RegisterSecretEnv(f.EnvVar)
			os.Setenv(f.EnvVar, value)
			envEntries[f.EnvVar] = value
			env[keyName] = "${" + f.EnvVar + "}"
			srv["env"] = env
		}
		mcpServers[i] = srv

	}
}
