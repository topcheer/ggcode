package main

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/auth"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/util"
)

// connectDiscoveryProtocols are the protocols whose model listing the
// discovery client speaks (provider.modelDiscoveryCandidates); the page hides
// the discover action for the others.
var connectDiscoveryProtocols = map[string]bool{
	"openai": true, "openai-responses": true, "anthropic": true, "gemini": true, "copilot": true,
}

// connectKeyStatus values are translated by the shell (trUI); the first three
// are shared with the /model picker's ModelOption.KeyStatus.
const (
	connectKeyReady    = "key ready"
	connectVendorKey   = "vendor key"
	connectKeyMissing  = "key missing"
	connectOAuth       = "oauth"
	connectLoggedIn    = "logged in"
	connectNotLoggedIn = "not logged in"
	connectDevEcoLogin = "not logged in: enter to log in"
	connectNoEndpoint  = "(no endpoint)"
)

// connectDiscoveryTimeout bounds one ForceDiscoverModels call.
const connectDiscoveryTimeout = 20 * time.Second

// tuiConnect hosts the /connect page. It turns the config into secret-free
// rows (ConnectInfo never carries a key value) and applies the page's saves
// through the config setters, so the YAML keeps `${VAR}` references and
// keys.env stays the only secret store. Nothing here writes a key into a
// string that reaches the shell.
type tuiConnect struct {
	cfg *config.Config
	ag  *agent.Agent
	hub *lanchat.Hub
	// curSession is the live session: when it carries its own selection the
	// agent runs that, not the config's (applySessionProvider).
	curSession func() *session.Session
	// modelsChanged re-reads the /model options after a structural change;
	// it must be safe to call from any thread.
	modelsChanged func()
	// The vendor logins' seams (tui_connect_login.go): a test server's client,
	// browser opener and Claude token endpoint; the zero value runs the shipped
	// defaults.
	loginHTTP      *http.Client
	loginOpenURL   func(string) error
	claudeTokenURL string
}

// connectUsableRef reports whether an api_key reference resolves to a value:
// empty and unexpanded `${VAR}` references do not.
func connectUsableRef(ref string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return false
	}
	v := strings.TrimSpace(config.ExpandEnv(ref))
	return v != "" && !strings.Contains(v, "${")
}

// connectEffectiveKeyRef mirrors config.resolveEffectiveAPIKeyRef for the
// status row: the endpoint key when it resolves, else the vendor key. Only the
// reference is handled here; the secret is expanded where it is used.
func connectEffectiveKeyRef(vendor config.VendorConfig, ep config.EndpointConfig) string {
	if connectUsableRef(ep.APIKey) {
		return strings.TrimSpace(ep.APIKey)
	}
	return strings.TrimSpace(vendor.APIKey)
}

// connectKeyStatus classifies the credential of an endpoint without exposing
// it: the status word, the env var NAME the key comes from ("" when none) and
// whether a request can be made with it.
func connectKeyStatus(vendor string, vc config.VendorConfig, endpoint string, ep config.EndpointConfig) (status, envVar string, usable bool) {
	authType := strings.ToLower(strings.TrimSpace(ep.AuthType))
	if authType == "oauth" {
		// An OAuth login has no key variable to set: no env hint (#6222 review).
		// The two logins the page runs itself (S5#40 / S5#41) say whether one
		// is stored, like the DevEco login below, instead of reading "oauth"
		// (a filled glyph) with no login behind it.
		if _, providerID, _ := connectLoginFor(vendor, endpoint, authType); providerID != "" {
			loggedIn, _, err := connectLoginState(providerID)
			if err != nil {
				debug.Log("tui2-connect", "login state of %s unavailable: %v", providerID, err)
			}
			if loggedIn {
				return connectLoggedIn, "", true
			}
			return connectNotLoggedIn, "", false
		}
		return connectOAuth, "", false
	}
	if vendor == auth.ProviderDevEco {
		// The channel takes a login, not a key (OnVendorLogin starts it).
		if auth.HasDevEcoLogin() {
			return connectLoggedIn, "", true
		}
		return connectDevEcoLogin, "", false
	}
	ref := connectEffectiveKeyRef(vc, ep)
	switch {
	case !connectUsableRef(ref):
		return connectKeyMissing, config.PreferredAPIKeyEnvVar(vendor, endpoint, vc.APIKey, ep.APIKey), false
	case !connectUsableRef(ep.APIKey):
		// The vendor's key is the one in use: name its variable, not the
		// endpoint reference that did not resolve (#6222 review).
		return connectVendorKey, config.PreferredAPIKeyEnvVar(vendor, "", vc.APIKey, ""), true
	default:
		return connectKeyReady, config.PreferredAPIKeyEnvVar(vendor, endpoint, vc.APIKey, ep.APIKey), true
	}
}

// connectEndpointModels lists the models the picker offers for an endpoint:
// the configured list plus the selected / default model, unique, in order.
func connectEndpointModels(cfg *config.Config, vendor, endpoint string) []string {
	vc, ok := cfg.Vendors[vendor]
	if !ok {
		return nil
	}
	ep := vc.Endpoints[endpoint]
	models := make([]string, 0, len(ep.Models)+2)
	add := func(m string) {
		m = strings.TrimSpace(m)
		if m == "" {
			return
		}
		for _, existing := range models {
			if existing == m {
				return
			}
		}
		models = append(models, m)
	}
	for _, m := range ep.Models {
		add(m)
	}
	add(ep.SelectedModel)
	add(ep.DefaultModel)
	if cfg.Vendor == vendor && cfg.Endpoint == endpoint {
		add(cfg.Model)
	}
	return models
}

// connectMergeModels is the list SetEndpointModels receives: the current
// models (discovery appends, it never drops a configured model) plus the new
// ones, unique.
func connectMergeModels(cfg *config.Config, vendor, endpoint string, add []string) []string {
	models := connectEndpointModels(cfg, vendor, endpoint)
	for _, m := range add {
		m = strings.TrimSpace(m)
		if m == "" {
			continue
		}
		dup := false
		for _, existing := range models {
			if existing == m {
				dup = true
				break
			}
		}
		if !dup {
			models = append(models, m)
		}
	}
	return models
}

// infos builds the page rows: one per endpoint, sorted by vendor then
// endpoint; a vendor without endpoints gets one placeholder row.
func (c *tuiConnect) infos() []tui2.ConnectInfo {
	if c == nil || c.cfg == nil {
		return nil
	}
	cfg := c.cfg
	vendors := make([]string, 0, len(cfg.Vendors))
	for vendor := range cfg.Vendors {
		vendors = append(vendors, vendor)
	}
	sort.Strings(vendors)
	out := make([]tui2.ConnectInfo, 0)
	for _, vendor := range vendors {
		vc := cfg.Vendors[vendor]
		vendorName, _ := cfg.ResolveDisplayName(vendor, "")
		endpoints := make([]string, 0, len(vc.Endpoints))
		for endpoint := range vc.Endpoints {
			endpoints = append(endpoints, endpoint)
		}
		sort.Strings(endpoints)
		if len(endpoints) == 0 {
			out = append(out, tui2.ConnectInfo{
				Vendor: vendor, VendorName: vendorName, EndpointName: connectNoEndpoint,
				Deletable: vendor != auth.ProviderDevEco,
			})
			continue
		}
		for _, endpoint := range endpoints {
			ep := vc.Endpoints[endpoint]
			_, endpointName := cfg.ResolveDisplayName(vendor, endpoint)
			status, envVar, _ := connectKeyStatus(vendor, vc, endpoint, ep)
			protocol := strings.TrimSpace(ep.Protocol)
			if protocol == "" {
				protocol = "openai"
			}
			authType := strings.ToLower(strings.TrimSpace(ep.AuthType))
			row := tui2.ConnectInfo{
				Vendor:            vendor,
				VendorName:        vendorName,
				Endpoint:          endpoint,
				EndpointName:      endpointName,
				Protocol:          protocol,
				BaseURL:           strings.TrimSpace(ep.BaseURL),
				AuthType:          authType,
				KeyStatus:         status,
				KeyEnvVar:         envVar,
				Models:            connectEndpointModels(cfg, vendor, endpoint),
				ContextWindow:     ep.ContextWindow,
				MaxTokens:         ep.MaxTokens,
				Active:            cfg.Vendor == vendor && cfg.Endpoint == endpoint,
				SupportsDiscovery: connectDiscoveryProtocols[protocol],
				Deletable:         vendor != auth.ProviderDevEco,
			}
			// The Copilot / Claude oauth rows offer their login (S5#40 / S5#41).
			connectLoginRow(&row, vendor, endpoint, authType)
			out = append(out, row)
		}
	}
	return out
}

// connectRedact strips a typed key from an error text: the setters never echo
// a key, this is the belt on top.
func connectRedact(err error, secret string) error {
	if err == nil || strings.TrimSpace(secret) == "" {
		return err
	}
	msg := err.Error()
	if strings.Contains(msg, secret) {
		return fmt.Errorf("%s", strings.ReplaceAll(msg, secret, "[REDACTED]"))
	}
	return err
}

// save applies one form. Order matters (config_keys writes keys.env and the
// process env before the YAML is saved): structural change first, saved, then
// the key, then saved again - a failed save never leaves a vendor that exists
// only in memory with its key already in keys.env.
func (c *tuiConnect) save(in tui2.ConnectConfigInfo) error {
	if c == nil || c.cfg == nil {
		return hostSentence("config unavailable")
	}
	cfg := c.cfg
	vendor := strings.TrimSpace(in.Vendor)
	endpoint := strings.TrimSpace(in.Endpoint)
	secret := strings.TrimSpace(in.APIKey)
	var err error
	switch in.Mode {
	case "vendor":
		// A new vendor and its first endpoint: the single-form equivalent of
		// the legacy five-step wizard.
		if vendor == "" || endpoint == "" {
			return hostSentence("vendor and endpoint names are required")
		}
		if err = cfg.AddVendor(vendor, strings.TrimSpace(in.VendorName), ""); err != nil {
			break
		}
		if err = cfg.SaveScoped("global"); err != nil {
			err = hostSentence("vendor %s added, but writing the config failed: %s", vendor, err)
			break
		}
		if err = cfg.AddEndpoint(vendor, endpoint, in.Protocol, strings.TrimSpace(in.BaseURL), ""); err != nil {
			break
		}
		if secret != "" {
			if err = cfg.SetEndpointAPIKey(vendor, endpoint, secret, false); err != nil {
				break
			}
		}
		err = cfg.SaveScoped("global")
	case "endpoint":
		if err = cfg.AddEndpoint(vendor, endpoint, in.Protocol, strings.TrimSpace(in.BaseURL), ""); err != nil {
			break
		}
		if secret != "" {
			if err = cfg.SetEndpointAPIKey(vendor, endpoint, secret, false); err != nil {
				break
			}
		}
		err = cfg.SaveScoped("global")
	case "key":
		if secret == "" && !in.ClearKey {
			// Blank keeps the current key (the form's "leave blank to keep").
			return nil
		}
		if err = cfg.SetEndpointAPIKey(vendor, endpoint, secret, in.VendorScoped); err != nil {
			break
		}
		if err = cfg.Save(); err != nil {
			break
		}
		// Rotate / clear applies to the live agent now: the next turn uses it.
		if err = c.resyncProvider(vendor, endpoint); err != nil {
			err = hostSentence("key saved, but the live provider could not be refreshed: %s", err)
		}
	case "url":
		if err = cfg.AddEndpoint(vendor, endpoint, in.Protocol, strings.TrimSpace(in.BaseURL), ""); err != nil {
			break
		}
		if err = cfg.SaveScoped("global"); err != nil {
			break
		}
		err = c.resyncProvider(vendor, endpoint)
	case "limits":
		if err = cfg.SetEndpointModelLimits(vendor, endpoint, in.ContextWindow, in.MaxTokens); err != nil {
			break
		}
		err = c.resyncProvider(vendor, endpoint)
	case "models":
		if err = cfg.SetEndpointModels(vendor, endpoint, connectMergeModels(cfg, vendor, endpoint, in.Models)); err != nil {
			break
		}
		err = cfg.SaveScoped("global")
	default:
		return fmt.Errorf("unknown connect form %q", in.Mode)
	}
	if err != nil {
		return connectRedact(err, secret)
	}
	c.modelsChanged()
	return nil
}

// remove deletes an endpoint (clearing its keys.env entry first -
// config.RemoveEndpoint would orphan it) or a vendor (config.RemoveVendor
// clears its keys). The active selection is refused, and so is the endpoint
// (or vendor) the live session runs on its own - applySessionProvider keeps
// running it even when it is not the config's active one, so deleting it left
// that run pointing at a removed endpoint (#6222 review). Every refusal is a
// *tui2.ConnectRefusal naming the selection and pointing at /model: the
// panel shows that reason as the delete error instead of the provider
// fallback, which would drop the hint.
// refusal is the host's reasoned "no" to a /connect delete: Reason is the
// English sentence (Error()), Key/Args let the /connect panel render it in the
// interface language (tui2.connectSafeError) instead of "删除失败：<English>"
// (#6232 A8b-1). The keys live in all ten tui2 catalogs; hostSentence (below)
// carries the host's non-refusal sentences in the same shape (L2b e1).
func refusal(format string, args ...any) *tui2.ConnectRefusal {
	return hostSentence(format, args...)
}

// hostSentence is the host's own user-facing sentence for a /connect failure
// that is not a refusal - a config that could not be written, a live provider
// that could not be refreshed, a vendor / endpoint that is not configured -
// in the same *tui2.ConnectRefusal shape as refusal: the panel renders the
// key in the interface language (tui2.connectSafeError) instead of
// "<op> failed: <English>" (L2b e1). The underlying error is flattened into
// the sentence (%s): nothing unwraps these, and the keys are catalog text.
// The keys live in all ten tui2 catalogs.
func hostSentence(format string, args ...any) *tui2.ConnectRefusal {
	return &tui2.ConnectRefusal{Reason: fmt.Sprintf(format, args...), Key: format, Args: args}
}

func (c *tuiConnect) remove(kind, vendor, endpoint string) error {
	if c == nil || c.cfg == nil {
		return hostSentence("config unavailable")
	}
	cfg := c.cfg
	var err error
	switch kind {
	case "endpoint":
		if cfg.Vendor == vendor && cfg.Endpoint == endpoint {
			return refusal("%s/%s is the active endpoint - switch with /model first", vendor, endpoint)
		}
		if v, e, ok := c.sessionSelection(); ok && v == vendor && e == endpoint {
			return refusal("%s/%s is the endpoint of the current session - switch with /model first", vendor, endpoint)
		}
		if err = cfg.SetEndpointAPIKey(vendor, endpoint, "", false); err != nil {
			break
		}
		err = cfg.RemoveEndpoint(vendor, endpoint)
	case "vendor":
		if cfg.Vendor == vendor {
			return refusal("%s is the active vendor - switch with /model first", vendor)
		}
		if v, _, ok := c.sessionSelection(); ok && v == vendor {
			return refusal("%s is the vendor of the current session - switch with /model first", vendor)
		}
		err = cfg.RemoveVendor(vendor)
	default:
		return fmt.Errorf("unknown delete kind %q", kind)
	}
	if err != nil {
		return err
	}
	if err = cfg.SaveScoped("global"); err != nil {
		return err
	}
	c.modelsChanged()
	return nil
}

// sessionSelection is the selection the live session runs (the same
// resolution as resyncProvider / applySessionProvider): the session's own
// vendor/endpoint when it carries one, the config's otherwise. ok is false
// without a live session.
func (c *tuiConnect) sessionSelection() (vendor, endpoint string, ok bool) {
	if c.curSession == nil {
		return "", "", false
	}
	cur := c.curSession()
	if cur == nil {
		return "", "", false
	}
	curVendor, curEndpoint := strings.TrimSpace(cur.Vendor), strings.TrimSpace(cur.Endpoint)
	if curVendor == "" && curEndpoint == "" {
		return "", "", false
	}
	return util.FirstNonEmpty(curVendor, c.cfg.Vendor), util.FirstNonEmpty(curEndpoint, c.cfg.Endpoint), true
}

// discover prepares a model listing for the endpoint with the discovery
// cache bypassed (a key change must reach the endpoint): it resolves the
// endpoint and returns the network listing. It runs on the UI goroutine -
// Config has no lock, so the resolve must not race a UI save - and only the
// returned listing runs off the UI thread (#6222 review); the result is
// persisted by discovered, back on the UI goroutine.
func (c *tuiConnect) discover(vendor, endpoint string) (list func() ([]string, error), err error) {
	if c == nil || c.cfg == nil {
		return nil, hostSentence("config unavailable")
	}
	cfg := c.cfg
	resolved, err := cfg.ResolveEndpoint(vendor, endpoint)
	if err != nil {
		// An endpoint without a model yet (just added) still lists its models.
		if resolved, err = c.resolveForDiscovery(vendor, endpoint); err != nil {
			return nil, err
		}
	}
	return func() ([]string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), connectDiscoveryTimeout)
		defer cancel()
		return provider.ForceDiscoverModels(ctx, resolved)
	}, nil
}

// discovered merges a listing into the endpoint's configured models (it
// never drops a configured model), saves and refreshes the /model options so
// the picker offers them. It writes the config, so it must run on the UI
// goroutine (#6222 review); the panel calls it from its UI post.
func (c *tuiConnect) discovered(vendor, endpoint string, models []string) error {
	if c == nil || c.cfg == nil {
		return hostSentence("config unavailable")
	}
	cfg := c.cfg
	if err := cfg.SetEndpointModels(vendor, endpoint, connectMergeModels(cfg, vendor, endpoint, models)); err != nil {
		return err
	}
	if err := cfg.SaveScoped("global"); err != nil {
		return err
	}
	c.modelsChanged()
	return nil
}

// resolveForDiscovery resolves an endpoint the way ResolveEndpointSelection
// does, minus the model requirement (the key reference is expanded here and
// handed to the discovery client, which redacts it in its errors).
func (c *tuiConnect) resolveForDiscovery(vendor, endpoint string) (*config.ResolvedEndpoint, error) {
	cfg := c.cfg
	vc, ok := cfg.Vendors[vendor]
	if !ok {
		return nil, hostSentence("vendor %s is not configured", vendor)
	}
	ep, ok := vc.Endpoints[endpoint]
	if !ok {
		return nil, hostSentence("endpoint %s is not configured for vendor %s", endpoint, vendor)
	}
	baseURL := strings.TrimSpace(ep.BaseURL)
	if baseURL == "" {
		return nil, hostSentence("endpoint %s has no base_url configured", endpoint)
	}
	authType := strings.ToLower(strings.TrimSpace(ep.AuthType))
	if authType == "" {
		authType = "api_key"
	}
	return &config.ResolvedEndpoint{
		VendorID:     vendor,
		EndpointID:   endpoint,
		EndpointName: endpoint,
		Protocol:     ep.Protocol,
		AuthType:     authType,
		BaseURL:      baseURL,
		APIKey:       config.ExpandEnv(connectEffectiveKeyRef(vc, ep)),
	}, nil
}

// resyncProvider re-resolves the live selection and swaps the agent's
// provider, so the next request carries the new key / URL / limits. The live
// selection is the session's when it carries one (applySessionProvider), the
// config's otherwise; an edit to another endpoint needs nothing - activation
// resolves a fresh provider.
func (c *tuiConnect) resyncProvider(vendor, endpoint string) error {
	if c.ag == nil {
		return nil
	}
	v, e, m := c.cfg.Vendor, c.cfg.Endpoint, c.cfg.Model
	if cur := c.curSession(); cur != nil && (strings.TrimSpace(cur.Vendor) != "" || strings.TrimSpace(cur.Endpoint) != "") {
		v = util.FirstNonEmpty(strings.TrimSpace(cur.Vendor), v)
		e = util.FirstNonEmpty(strings.TrimSpace(cur.Endpoint), e)
		m = util.FirstNonEmpty(strings.TrimSpace(cur.Model), m)
	}
	if v != vendor || e != endpoint {
		return nil
	}
	resolved, prov, err := agentruntime.ResolveSelection(c.cfg, v, e, m)
	if err != nil {
		return err
	}
	agentruntime.ApplyProviderToAgent(c.ag, prov, resolved)
	if c.hub != nil {
		c.hub.SetModel(resolved.Model)
	}
	return nil
}
