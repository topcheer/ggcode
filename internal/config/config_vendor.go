package config

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/auth"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/util"
)

func (c *Config) ResolveActiveEndpoint() (*ResolvedEndpoint, error) {
	return c.ResolveEndpointSelection(c.Vendor, c.Endpoint, c.Model)
}

func (c *Config) ResolveEndpoint(vendor, endpoint string) (*ResolvedEndpoint, error) {
	return c.ResolveEndpointSelection(vendor, endpoint, "")
}

func (c *Config) ResolveEndpointSelection(vendor, endpoint, model string) (*ResolvedEndpoint, error) {
	if c == nil {
		return nil, fmt.Errorf("config is nil")
	}
	vc, ok := c.Vendors[vendor]
	if !ok {
		return nil, fmt.Errorf("vendor %q is not configured", vendor)
	}
	ep, ok := vc.Endpoints[endpoint]
	if !ok {
		return nil, fmt.Errorf("endpoint %q is not configured for vendor %q", endpoint, vendor)
	}
	model = strings.TrimSpace(model)
	if model == "" {
		model = strings.TrimSpace(ep.SelectedModel)
	}
	if model == "" {
		model = strings.TrimSpace(ep.DefaultModel)
	}
	if model == "" {
		return nil, fmt.Errorf("endpoint %q for vendor %q has no active model", endpoint, vendor)
	}

	apiKey := resolveEffectiveAPIKeyRef(ep.APIKey, vc.APIKey)

	apiKey = ExpandEnv(apiKey)
	authType := strings.TrimSpace(ep.AuthType)
	if authType == "" {
		authType = "api_key"
	}
	baseURL := strings.TrimSpace(ep.BaseURL)
	enterpriseURL := ""
	if authType == "oauth" && vendor == auth.ProviderGitHubCopilot {
		info, err := auth.DefaultStore().Load(auth.ProviderGitHubCopilot)
		if err != nil {
			return nil, err
		}
		if info != nil {
			if apiKey == "" {
				apiKey = strings.TrimSpace(info.AccessToken)
			}
			enterpriseURL = strings.TrimSpace(info.EnterpriseURL)
			if endpoint == "enterprise" && enterpriseURL != "" {
				baseURL = auth.CopilotAPIBaseURL(enterpriseURL)
			} else if endpoint == "github.com" && baseURL == "" {

				baseURL = auth.CopilotAPIBaseURL("")
			}
		}
	}
	if authType == "oauth" && vendor == auth.ProviderAnthropic {
		info, err := auth.DefaultStore().Load(auth.ProviderAnthropic)
		if err != nil {
			return nil, err
		}
		if info != nil {
			if info.IsExpired() && strings.TrimSpace(info.RefreshToken) != "" {

				apiKey, err = refreshClaudeOAuthToken(auth.DefaultStore())
				if err != nil {
					return nil, err
				}
			} else {

				if info.IsExpired() {
					debug.Log("config", "claude oauth: expired token with no refresh token (re-authentication required)")
					return nil, fmt.Errorf("claude oauth: token expired and no refresh token available; run /login to re-authenticate")
				}
				apiKey = strings.TrimSpace(info.AccessToken)

				if apiKey == "" {
					debug.Log("config", "claude oauth: unexpired token has empty access token (re-authentication required)")
					return nil, fmt.Errorf("claude oauth: stored token has no access token; run /login to re-authenticate")
				}
			}
		}
	}
	if authType == "oauth" && vendor == "opencode" {
		info, err := auth.DefaultStore().Load("opencode")
		if err != nil {
			return nil, err
		}
		if info != nil {
			if info.IsExpired() && strings.TrimSpace(info.RefreshToken) != "" {

				apiKey, err = refreshOpenCodeOAuthToken(auth.DefaultStore())
				if err != nil {
					return nil, err
				}
			} else {

				if info.IsExpired() {
					debug.Log("config", "opencode oauth: expired token with no refresh token (re-login required)")
					return nil, fmt.Errorf("opencode oauth: token expired and no refresh token available; run `ggcode login opencode` to re-authenticate")
				}
				apiKey = strings.TrimSpace(info.AccessToken)
				if apiKey == "" {
					debug.Log("config", "opencode oauth: stored token has no access token (re-login required)")
					return nil, fmt.Errorf("opencode oauth: stored token has no access token; run `ggcode login opencode` to re-authenticate")
				}
			}
		}
	}
	if authType == "oauth" && vendor == auth.ProviderDevEco && apiKey == "" {
		// The channel has no API key: the token is minted from the DevEco Code CLI's
		// login and renewed by the provider while the session runs. A static api_key,
		// when one is set, is left alone.
		token, err := auth.DefaultDevEcoTokenSource().Token(context.Background())
		if err != nil {
			return nil, err
		}
		apiKey = token
	}
	if baseURL == "" {
		return nil, fmt.Errorf("endpoint %q for vendor %q has no base_url configured", endpoint, vendor)
	}

	maxTokens := 0
	contextWindow := 0

	requestTimeout := time.Duration(0)
	maxRetries := 0
	mlPresent := false
	if ml, ok := ep.ModelLimits[model]; ok {
		mlPresent = true
		maxTokens = ml.MaxTokens
		contextWindow = ml.ContextWindow
		requestTimeout = ml.RequestTimeout
		maxRetries = ml.MaxRetries
	}
	if maxTokens == 0 {
		maxTokens = ep.MaxTokens
	}
	if !mlPresent {

		if requestTimeout <= 0 {
			requestTimeout = ep.RequestTimeout
		}
		if maxRetries <= 0 {
			maxRetries = ep.MaxRetries
		}
	}
	if maxTokens == 0 {
		maxTokens = inferMaxOutputTokens(model, ep.Protocol)
	}
	if contextWindow <= 0 {
		contextWindow = ep.ContextWindow
	}
	if contextWindow <= 0 {
		contextWindow = inferContextWindow(model, ep.Protocol)
	}
	supportsVision := inferVisionSupport(model, ep.Protocol)
	if ep.SupportsVision != nil {
		supportsVision = *ep.SupportsVision
	}
	strictTools := false
	if ep.StrictTools != nil {
		strictTools = *ep.StrictTools
	}
	return &ResolvedEndpoint{
		VendorID:            vendor,
		VendorName:          localizedVendorDisplay(vendor, util.FirstNonEmpty(vc.DisplayName, vendor), c.Language),
		EndpointID:          endpoint,
		EndpointName:        localizedEndpointDisplay(vendor, endpoint, util.FirstNonEmpty(ep.DisplayName, endpoint), c.Language),
		Protocol:            ep.Protocol,
		AuthType:            authType,
		BaseURL:             baseURL,
		APIKey:              apiKey,
		EnterpriseURL:       enterpriseURL,
		Model:               model,
		ContextWindow:       contextWindow,
		MaxTokens:           maxTokens,
		ReasoningEffort:     util.FirstNonEmpty(strings.TrimSpace(ep.ReasoningEffort), DefaultReasoningEffort),
		Logprobs:            ep.Logprobs,
		TextVerbosity:       strings.TrimSpace(ep.TextVerbosity),
		ToolChoice:          strings.TrimSpace(ep.ToolChoice),
		ServerTools:         append([]ServerToolConfig(nil), ep.ServerTools...),
		MemoryTool:          ep.MemoryTool,
		ThinkingMode:        strings.TrimSpace(ep.ThinkingMode),
		ContextEditing:      strings.TrimSpace(ep.ContextEditing),
		SupportsVision:      supportsVision,
		Models:              append([]string(nil), ep.Models...),
		Tags:                append([]string(nil), ep.Tags...),
		StrictTools:         strictTools,
		StrictToolsAllow:    append([]string(nil), ep.StrictToolsAllow...),
		ServiceTier:         strings.TrimSpace(ep.ServiceTier),
		RequestTimeout:      requestTimeout,
		MaxRetries:          maxRetries,
		ResponsesBackground: ep.ResponsesBackground,
	}, nil
}

func (c *Config) ResolveDisplayName(vendor, endpoint string) (vendorDisplay, endpointDisplay string) {
	vendorDisplay = vendor
	endpointDisplay = endpoint
	if c == nil {
		return
	}
	if vc, ok := c.Vendors[vendor]; ok {
		if vc.DisplayName != "" {
			vendorDisplay = localizedVendorDisplay(vendor, vc.DisplayName, c.Language)
		}
		if ep, ok := vc.Endpoints[endpoint]; ok {
			epName := ep.DisplayName
			if epName == "" {
				epName = endpoint
			}
			endpointDisplay = localizedEndpointDisplay(vendor, endpoint, epName, c.Language)
		}
	}
	return
}

func (c *Config) VendorNames() []string {
	if c == nil {
		return nil
	}
	names := make([]string, 0, len(c.Vendors))
	for name := range c.Vendors {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (c *Config) EndpointNames(vendor string) []string {
	if c == nil {
		return nil
	}
	vc, ok := c.Vendors[vendor]
	if !ok {
		return nil
	}
	names := make([]string, 0, len(vc.Endpoints))
	for name := range vc.Endpoints {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (c *Config) ActiveEndpointConfig() *EndpointConfig {
	if c == nil {
		return nil
	}
	vc, ok := c.Vendors[c.Vendor]
	if !ok {
		return nil
	}
	ep, ok := vc.Endpoints[c.Endpoint]
	if !ok {
		return nil
	}
	return &ep
}

func (c *Config) SetActiveSelection(vendor, endpoint, model string) error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	vc, ok := c.Vendors[vendor]
	if !ok {
		return fmt.Errorf("vendor %q is not configured", vendor)
	}
	ep, ok := vc.Endpoints[endpoint]
	if !ok {
		return fmt.Errorf("endpoint %q is not configured for vendor %q", endpoint, vendor)
	}
	if model == "" {
		model = util.FirstNonEmpty(ep.SelectedModel, ep.DefaultModel)
	}
	if model == "" {
		return fmt.Errorf("endpoint %q for vendor %q has no model configured", endpoint, vendor)
	}
	ep.SelectedModel = model
	vc.Endpoints[endpoint] = ep
	c.Vendors[vendor] = vc
	c.Vendor = vendor
	c.Endpoint = endpoint
	c.Model = model
	return nil
}

func (c *Config) SetEndpointModels(vendor, endpoint string, models []string) error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	vc, ok := c.Vendors[vendor]
	if !ok {
		return fmt.Errorf("vendor %q is not configured", vendor)
	}
	ep, ok := vc.Endpoints[endpoint]
	if !ok {
		return fmt.Errorf("endpoint %q is not configured for vendor %q", endpoint, vendor)
	}
	ep.Models = uniqueNonEmptyStrings(append(models, ep.SelectedModel)...)
	vc.Endpoints[endpoint] = ep
	c.Vendors[vendor] = vc
	if c.Vendor == vendor && c.Endpoint == endpoint {
		c.normalizeActiveModel()
	}
	c.markVendorEdited(vendor)
	return nil
}

func (c *Config) UpsertMCPServer(server MCPServerConfig) (replaced bool) {
	if c == nil {
		return false
	}

	c.clearMCPDeleted(server.Name)
	for i, existing := range c.MCPServers {
		if existing.Name != server.Name {
			continue
		}
		c.MCPServers[i] = patchMCPServerConfig(existing, server)
		return true
	}
	c.MCPServers = append(c.MCPServers, server)
	return false
}

func patchMCPServerConfig(base, patch MCPServerConfig) MCPServerConfig {
	merged := base

	if patch.Type != "" && patch.Type != merged.Type {

		if patch.Type == "http" || patch.Type == "sse" || patch.Type == "ws" {
			merged.Command = ""
			merged.Args = nil
		}

		if patch.Type == "stdio" {
			merged.URL = ""
			merged.Headers = nil
		}
	}

	if patch.Type != "" {
		merged.Type = patch.Type
	}
	if patch.CommandClear {

		merged.Command = ""
	} else if patch.Command != "" {
		merged.Command = patch.Command
	}
	if patch.URLClear {
		merged.URL = ""
	} else if patch.URL != "" {
		merged.URL = patch.URL
	}
	if patch.Args != nil {
		merged.Args = patch.Args
	}
	if patch.Env != nil {
		merged.Env = patch.Env
	}
	if patch.Headers != nil {
		merged.Headers = patch.Headers
	}
	return merged
}

func (c *Config) RemoveMCPServer(name string) bool {
	if c == nil {
		return false
	}
	for i, server := range c.MCPServers {
		if server.Name != name {
			continue
		}
		c.MCPServers = append(c.MCPServers[:i], c.MCPServers[i+1:]...)
		c.recordMCPDeleted(name)
		return true
	}
	return false
}

func (c *Config) RecordMCPDeleted(name string) { c.recordMCPDeleted(name) }

func (c *Config) ClearMCPDeleted(name string) { c.clearMCPDeleted(name) }

func (c *Config) recordMCPDeleted(name string) {
	if c == nil || strings.TrimSpace(name) == "" {
		return
	}
	for _, existing := range c.DeletedMCPServers {
		if existing == name {
			return
		}
	}
	c.DeletedMCPServers = append(c.DeletedMCPServers, name)
	if err := SaveMCPDeleted(c.externalConfigDir(), c.DeletedMCPServers); err != nil {
		debug.Log("config", "failed to save mcp tombstones: %v", err)
	}
}

func (c *Config) clearMCPDeleted(name string) {
	if c == nil {
		return
	}
	kept := c.DeletedMCPServers[:0]
	for _, existing := range c.DeletedMCPServers {
		if existing != name {
			kept = append(kept, existing)
		}
	}
	if len(kept) == len(c.DeletedMCPServers) {
		return
	}
	c.DeletedMCPServers = kept
	if err := SaveMCPDeleted(c.externalConfigDir(), c.DeletedMCPServers); err != nil {
		debug.Log("config", "failed to save mcp tombstones: %v", err)
	}
}

func (c *Config) SaveMCPServers() error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	configDir := c.externalConfigDir()
	return SaveMCPServers(configDir, c.MCPServers)
}

func (c *Config) SaveMCPServersScoped(scope string) error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	c.saveScope = scope
	return c.SaveMCPServers()
}

func (c *Config) AddEndpoint(vendor, endpointName, protocol, baseURL, apiKey string) error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	vc, ok := c.Vendors[vendor]
	if !ok {
		return fmt.Errorf("vendor %q is not configured", vendor)
	}
	if endpointName == "" {
		return fmt.Errorf("endpoint name cannot be empty")
	}

	isNew := false
	if _, exists := vc.Endpoints[endpointName]; !exists {
		isNew = true
	}
	if protocol == "" && isNew {
		protocol = "openai"
	}

	ep := EndpointConfig{
		Protocol: protocol,
		BaseURL:  strings.TrimSpace(baseURL),
	}

	apiKey = strings.TrimSpace(apiKey)
	if apiKey != "" {
		if _, isRef := envReferenceVarName(apiKey); isRef {
			ep.APIKey = apiKey
		} else {
			envVarName := preferredEndpointAPIKeyEnvVar(vendor, endpointName)
			util.RegisterSecretEnv(envVarName)
			os.Setenv(envVarName, apiKey)

			if err := writeKeysEnv(map[string]string{envVarName: apiKey}); err != nil {

				os.Unsetenv(envVarName)
				return fmt.Errorf("persisting API key for %s/%s: %w", vendor, endpointName, err)
			}
			ep.APIKey = "${" + envVarName + "}"
		}
	}

	if vc.Endpoints == nil {
		vc.Endpoints = make(map[string]EndpointConfig)
	}

	if existing, ok := vc.Endpoints[endpointName]; ok {
		if ep.Protocol != "" {
			existing.Protocol = ep.Protocol
		}
		if ep.BaseURL != "" {
			existing.BaseURL = ep.BaseURL
		}
		if ep.APIKey != "" {
			existing.APIKey = ep.APIKey
		}
		ep = existing
	}
	vc.Endpoints[endpointName] = ep
	c.Vendors[vendor] = vc
	c.markVendorEdited(vendor)
	return nil
}

func (c *Config) RemoveEndpoint(vendor, endpoint string) error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	vc, ok := c.Vendors[vendor]
	if !ok {
		return fmt.Errorf("vendor %q is not configured", vendor)
	}
	if _, ok := vc.Endpoints[endpoint]; !ok {
		return fmt.Errorf("endpoint %q does not exist under vendor %q", endpoint, vendor)
	}
	delete(vc.Endpoints, endpoint)
	c.Vendors[vendor] = vc

	if c.Vendor == vendor && c.Endpoint == endpoint {
		c.Endpoint = ""
		for name := range vc.Endpoints {
			if c.Endpoint == "" || name < c.Endpoint {
				c.Endpoint = name
			}
		}
		if c.Endpoint == "" {

			otherVendors := make([]string, 0, len(c.Vendors))
			for vName := range c.Vendors {
				if vName == vendor {
					continue
				}
				otherVendors = append(otherVendors, vName)
			}
			sort.Strings(otherVendors)
			for _, vName := range otherVendors {
				eps := make([]string, 0, len(c.Vendors[vName].Endpoints))
				for epName := range c.Vendors[vName].Endpoints {
					eps = append(eps, epName)
				}
				if len(eps) == 0 {
					continue
				}
				sort.Strings(eps)
				c.Vendor = vName
				c.Endpoint = eps[0]
				break
			}
		}
	}
	c.markVendorEdited(vendor)
	return nil
}

func (c *Config) AddVendor(name, displayName, apiKey string) error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	if name == "" {
		return fmt.Errorf("vendor name cannot be empty")
	}
	if _, ok := c.Vendors[name]; ok {
		return fmt.Errorf("vendor %q already exists", name)
	}
	vc := VendorConfig{
		DisplayName: displayName,
		Endpoints:   make(map[string]EndpointConfig),
	}
	apiKey = strings.TrimSpace(apiKey)
	if apiKey != "" {
		if _, isRef := envReferenceVarName(apiKey); isRef {
			vc.APIKey = apiKey
		} else {
			envVarName := preferredEndpointAPIKeyEnvVar(name, "default")
			util.RegisterSecretEnv(envVarName)
			os.Setenv(envVarName, apiKey)

			if err := writeKeysEnv(map[string]string{envVarName: apiKey}); err != nil {

				os.Unsetenv(envVarName)
				return fmt.Errorf("persisting API key for vendor %q: %w", name, err)
			}
			syncVendorKeyEnv(name, apiKey)
			vc.APIKey = "${" + envVarName + "}"
		}
	}
	c.Vendors[name] = vc
	c.markVendorEdited(name)
	return nil
}

func (c *Config) RemoveVendor(name string) error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	if _, ok := c.Vendors[name]; !ok {
		return fmt.Errorf("vendor %q not found", name)
	}

	vc := c.Vendors[name]
	if vc.APIKey != "" {
		clearAPIKeyRefEnv(vc.APIKey)
	}
	// Endpoint-scoped keys (${VENDOR_EP_API_KEY}) go with the vendor: the
	// /connect confirm dialog promises "every endpoint and key under it", and
	// leaving the refs behind kept the secrets in keys.env and the process env.
	epNames := make([]string, 0, len(vc.Endpoints))
	for epName := range vc.Endpoints {
		epNames = append(epNames, epName)
	}
	sort.Strings(epNames)
	for _, epName := range epNames {
		if ep := vc.Endpoints[epName]; ep.APIKey != "" {
			clearAPIKeyRefEnv(ep.APIKey)
		}
	}
	syncVendorKeyEnv(name, "")
	delete(c.Vendors, name)

	if c.Vendor == name {
		c.Vendor = ""
		c.Endpoint = ""

		vNames := make([]string, 0, len(c.Vendors))
		for vName := range c.Vendors {
			if vName == name {
				continue
			}
			vNames = append(vNames, vName)
		}
		sort.Strings(vNames)
		for _, vName := range vNames {
			eps := make([]string, 0, len(c.Vendors[vName].Endpoints))
			for epName := range c.Vendors[vName].Endpoints {
				eps = append(eps, epName)
			}
			if len(eps) == 0 {
				continue
			}
			sort.Strings(eps)
			c.Vendor = vName
			c.Endpoint = eps[0]
			break
		}
	}
	c.markVendorEdited(name)
	return nil
}

func (c *Config) SetEndpointModelLimits(vendor, endpoint string, contextWindow, maxTokens int) error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	vc, ok := c.Vendors[vendor]
	if !ok {
		return fmt.Errorf("vendor %q is not configured", vendor)
	}
	ep, ok := vc.Endpoints[endpoint]
	if !ok {
		return fmt.Errorf("endpoint %q is not configured for vendor %q", endpoint, vendor)
	}
	ep.ContextWindow = contextWindow
	ep.MaxTokens = maxTokens
	vc.Endpoints[endpoint] = ep
	c.Vendors[vendor] = vc
	c.markVendorEdited(vendor)
	return c.SaveScoped("global")
}

func isPermanentRefreshFailure(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "invalid_grant") || strings.Contains(msg, "invalid refresh token")
}

var claudeRefreshMu sync.Mutex

func refreshClaudeOAuthToken(store *auth.Store) (string, error) {
	claudeRefreshMu.Lock()
	defer claudeRefreshMu.Unlock()
	info, err := store.Load(auth.ProviderAnthropic)
	if err != nil {
		return "", err
	}
	if info == nil {
		return "", fmt.Errorf("claude oauth: credentials missing; run /login to re-authenticate")
	}
	if !info.IsExpired() {
		if at := strings.TrimSpace(info.AccessToken); at != "" {
			return at, nil
		}
	}
	if strings.TrimSpace(info.RefreshToken) == "" {
		return "", fmt.Errorf("claude oauth: token expired and no refresh token available; run /login to re-authenticate")
	}
	return refreshClaudeOAuthFrom(store, info)
}

// refreshClaudeOAuthFrom performs the refresh from the snapshot `stale` the
// caller just read and settles the result against the store with
// compare-and-swap semantics (auth.Store.SaveIfStale / DeleteIfStale).
// claudeRefreshMu only serializes goroutines of THIS process: two ggcode
// processes can load the same expired token and refresh it at once. Each then
// holds its own stale snapshot, and the one finishing later must neither
// overwrite the credential the other already stored nor - when the server
// rejects the already-rotated refresh token - delete it.
func refreshClaudeOAuthFrom(store *auth.Store, stale *auth.Info) (string, error) {
	refreshCtx, cancelRefresh := context.WithTimeout(context.Background(), 30*time.Second)
	refreshed, refreshErr := auth.RefreshClaudeToken(refreshCtx, stale.RefreshToken)
	cancelRefresh()
	if refreshErr == nil && refreshed != nil {
		kept, saveErr := store.SaveIfStale(stale, refreshed)
		if saveErr != nil {
			debug.Log("config", "claude oauth: token refreshed but persisting failed (refresh token lost on restart): %v", saveErr)
			return "", fmt.Errorf("claude oauth: refreshed token could not be persisted (disk/permission error); re-authenticate before restarting: %w", saveErr)
		}
		if kept == nil {
			return "", fmt.Errorf("claude oauth: credentials were removed by another process during the refresh; run /login to re-authenticate")
		}
		if at := strings.TrimSpace(kept.AccessToken); at != "" {
			return at, nil
		}
		return "", fmt.Errorf("claude oauth: refreshed token has no access token; run /login to re-authenticate")
	}

	if isPermanentRefreshFailure(refreshErr) {
		debug.Log("config", "claude oauth: refresh token permanently rejected (clearing dead token): %v", refreshErr)
		kept, delErr := store.DeleteIfStale(stale)
		if delErr != nil {
			debug.Log("config", "claude oauth: clearing dead token failed: %v", delErr)
		}
		// Another process already rotated the refresh token and stored the
		// result: that credential stays, and it serves this caller too.
		if kept != nil && !kept.IsExpired() {
			if at := strings.TrimSpace(kept.AccessToken); at != "" {
				return at, nil
			}
		}
	}
	debug.Log("config", "claude oauth: token refresh failed (re-authentication required): %v", refreshErr)
	return "", fmt.Errorf("claude oauth token refresh failed (run /login to re-authenticate): %w", refreshErr)
}

var openCodeRefreshMu sync.Mutex

func refreshOpenCodeOAuthToken(store *auth.Store) (string, error) {
	openCodeRefreshMu.Lock()
	defer openCodeRefreshMu.Unlock()
	info, err := store.Load("opencode")
	if err != nil {
		return "", err
	}
	if info == nil {
		return "", fmt.Errorf("opencode oauth: credentials missing; run `ggcode login opencode`")
	}
	if !info.IsExpired() {
		if at := strings.TrimSpace(info.AccessToken); at != "" {
			return at, nil
		}
	}
	if strings.TrimSpace(info.RefreshToken) == "" {
		return "", fmt.Errorf("opencode oauth: token expired and no refresh token available; run `ggcode login opencode`")
	}
	refreshCtx, cancelRefresh := context.WithTimeout(context.Background(), 30*time.Second)
	tok, refreshErr := auth.RefreshOpenCodeToken(refreshCtx, "", info.RefreshToken)
	cancelRefresh()
	if refreshErr == nil && tok != nil {
		next := &auth.Info{
			ProviderID:   "opencode",
			Type:         "oauth",
			AccessToken:  tok.AccessToken,
			RefreshToken: tok.RefreshToken,
			UpdatedAt:    time.Now(),
		}
		if tok.ExpiresIn > 0 {
			next.ExpiresAt = time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second)
		}
		// Compare-and-swap against the snapshot read above: a concurrent refresh in
		// another ggcode process must not be overwritten by this later result.
		kept, saveErr := store.SaveIfStale(info, next)
		if saveErr != nil {
			return "", fmt.Errorf("opencode oauth: refreshed token could not be persisted; re-run `ggcode login opencode` before restarting: %w", saveErr)
		}
		if kept == nil {
			return "", fmt.Errorf("opencode oauth: credentials were removed by another process during the refresh; run `ggcode login opencode`")
		}
		return strings.TrimSpace(kept.AccessToken), nil
	}

	if isPermanentRefreshFailure(refreshErr) {
		debug.Log("config", "opencode oauth: refresh token permanently rejected (clearing dead token): %v", refreshErr)
		// Only clears a token that is still the one this refresh tried; a newer
		// credential stored by another process is kept and used instead.
		kept, delErr := store.DeleteIfStale(info)
		if delErr != nil {
			debug.Log("config", "opencode oauth: clearing dead token failed: %v", delErr)
		}
		if kept != nil && !kept.IsExpired() {
			if at := strings.TrimSpace(kept.AccessToken); at != "" {
				return at, nil
			}
		}
	}
	return "", fmt.Errorf("opencode oauth token refresh failed (run `ggcode login opencode`): %w", refreshErr)
}
