package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

// The plain REPL always runs with a config snapshot; Save() writes a vendor
// back only when it was marked edited, so the former direct map writes stayed
// in memory (setkey.ok printed) and were gone on the next start.
func TestPlainEndpointWritersPersist(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "ggcode.yaml")
	yamlText := "language: en\nvendor: acme\nendpoint: ep1\nmodel: m1\nvendors:\n  acme:\n    endpoints:\n      ep1:\n        protocol: openai\n        base_url: https://acme.example\n        api_key: sk-OLD\n        default_model: m1\n        models: [m1]\n"
	if err := os.WriteFile(cfgPath, []byte(yamlText), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadWithInstance(cfgPath, tmp)
	if err != nil {
		t.Fatal(err)
	}
	captureStdout(t, func() { plainSetEndpointAPIKey(cfg, "sk-NEW-plain") })
	// Reload after the key alone: a later SetEndpointModels would mark the
	// vendor edited and mask a dropped key write.
	afterKey, err := config.LoadWithInstance(cfgPath, tmp)
	if err != nil {
		t.Fatal(err)
	}
	if got := afterKey.Vendors["acme"].Endpoints["ep1"].APIKey; got != "sk-NEW-plain" {
		t.Errorf("api key after reload = %q, want the key set from /endpoint --set-apikey", got)
	}
	captureStdout(t, func() { plainAddModel(cfg, "m2-plain", "") })

	reloaded, err := config.LoadWithInstance(cfgPath, tmp)
	if err != nil {
		t.Fatal(err)
	}
	ep := reloaded.Vendors["acme"].Endpoints["ep1"]
	if ep.APIKey != "sk-NEW-plain" {
		t.Errorf("api key after reload = %q, want the key set from /endpoint --set-apikey", ep.APIKey)
	}
	if len(ep.Models) != 2 || ep.Models[0] != "m1" || ep.Models[1] != "m2-plain" {
		t.Errorf("models after reload = %v, want [m1 m2-plain]", ep.Models)
	}
	if ep.DefaultModel != "m1" {
		t.Errorf("default model after reload = %q, want m1 (unchanged)", ep.DefaultModel)
	}
}
