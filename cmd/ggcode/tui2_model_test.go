package main

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/auth"
	"github.com/topcheer/ggcode/internal/auth/authtest"
	"github.com/topcheer/ggcode/internal/config"
)

func TestOpenTUIModelOptionsEnumeratesAndDeduplicates(t *testing.T) {
	cfg := &config.Config{
		Vendor:   "openai",
		Endpoint: "main",
		Model:    "gpt-live",
		Vendors: map[string]config.VendorConfig{
			"openai": {
				DisplayName: "OpenAI",
				Endpoints: map[string]config.EndpointConfig{
					"main":   {Models: []string{"gpt-a", "gpt-a"}, SelectedModel: "gpt-live"},
					"backup": {DefaultModel: "o-mini"},
				},
			},
			"anthropic": {
				Endpoints: map[string]config.EndpointConfig{
					"main": {Models: []string{"claude-x"}},
				},
			},
		},
	}
	got := openTUIModelOptions(cfg)
	want := []struct{ vendor, endpoint, model, vendorName string }{
		{"anthropic", "main", "claude-x", "anthropic"},
		{"openai", "backup", "o-mini", "OpenAI"},
		{"openai", "main", "gpt-a", "OpenAI"},
		{"openai", "main", "gpt-live", "OpenAI"},
	}
	if len(got) != len(want) {
		t.Fatalf("options = %+v, want %d entries", got, len(want))
	}
	for i, w := range want {
		o := got[i]
		if o.Vendor != w.vendor || o.Endpoint != w.endpoint || o.Model != w.model ||
			o.VendorName != w.vendorName || o.EndpointName != w.endpoint {
			t.Fatalf("option %d = %+v, want %+v", i, o, w)
		}
	}
	if got := openTUIModelOptions(nil); len(got) != 0 {
		t.Fatalf("nil config options = %+v", got)
	}
}

func devecoModelConfig() *config.Config {
	return &config.Config{
		Vendor: "deveco", Endpoint: "cn", Model: "glm-5.3",
		Vendors: map[string]config.VendorConfig{
			"deveco": {
				DisplayName: "DevEco Code",
				Endpoints: map[string]config.EndpointConfig{
					"cn": {AuthType: "oauth", Models: []string{"glm-5.3", "deepseek-x"}},
				},
			},
		},
	}
}

// DevEco Code options carry the login state instead of a key state: without a
// login they ask for Enter to start it; ggcode's own login counts.
func TestOpenTUIModelOptionsDevEcoLoginStatus(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("DEVECO_CONFIG_DIR", t.TempDir())
	for _, o := range openTUIModelOptions(devecoModelConfig()) {
		if !o.LoginBased || !o.LoginNeeded || o.KeyMissing || o.KeyStatus != "not logged in: enter to log in" {
			t.Fatalf("logged out option = %+v", o)
		}
	}

	sess := &auth.DevEcoSession{JWT: authtest.DevEcoJWTFor(t, time.Now().Add(time.Hour), "u-1"), ExpiresAt: time.Now().Add(time.Hour)}
	if err := auth.SaveDevEcoSession(sess, nil); err != nil {
		t.Fatal(err)
	}
	for _, o := range openTUIModelOptions(devecoModelConfig()) {
		if !o.LoginBased || o.LoginNeeded || o.KeyMissing || o.KeyStatus != "logged in" {
			t.Fatalf("logged in option = %+v", o)
		}
	}
}

// The interactive start offers the login only for the not-logged-in failure.
func TestDevEcoLoginNeeded(t *testing.T) {
	if !devEcoLoginNeeded(fmt.Errorf("resolving provider selection: %w", auth.ErrDevEcoNotLoggedIn)) {
		t.Fatal("wrapped not-logged-in error not recognized")
	}
	for _, err := range []error{nil, errors.New("deveco: not logged in"), fmt.Errorf("other: %w", auth.ErrDevEcoLoginCancelled)} {
		if devEcoLoginNeeded(err) {
			t.Fatalf("%v mistaken for the not-logged-in failure", err)
		}
	}
}
