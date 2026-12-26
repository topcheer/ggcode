package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The IM form pre-fills from the in-memory (expanded) values and writes every
// key back through SetIMAdapterExtra; the im.yaml patch used to put the
// secret back in plaintext (a full Save() only fixed it later, by minting a
// second variable). The patch now finishes like SaveIMConfig: ${VAR}
// references are restored and anything still plaintext is migrated.
func TestIMAdapterPatchKeepsEnvRefsAndMigratesPlaintext(t *testing.T) {
	withTestHome(t)
	tmp := t.TempDir()
	globalPath := filepath.Join(tmp, "ggcode.yaml")
	yamlText := "language: en\nim:\n  enabled: true\n  adapters:\n    mybot:\n      platform: telegram\n      enabled: true\n      extra:\n        bot_token: ${GGCODE_IM_MYBOT_BOT_TOKEN}\n"
	if err := os.WriteFile(globalPath, []byte(yamlText), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeKeysEnv(map[string]string{"GGCODE_IM_MYBOT_BOT_TOKEN": "sek-ABC123"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadWithInstance(globalPath, tmp)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.IM.Adapters["mybot"].Extra["bot_token"]; got != "sek-ABC123" {
		t.Fatalf("precondition: ${VAR} must be expanded in memory, got %q", got)
	}
	// What the form does: re-write the unchanged (expanded) value and add a
	// new secret-looking key in plaintext.
	if err := cfg.SetIMAdapterExtra("mybot", "bot_token", "sek-ABC123"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetIMAdapterExtra("mybot", "app_secret", "sek-NEW-99"); err != nil {
		t.Fatal(err)
	}
	imPath := IMPath(cfg.externalConfigDir())
	imData, err := os.ReadFile(imPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(imData), "${GGCODE_IM_MYBOT_BOT_TOKEN}") {
		t.Errorf("im.yaml lost its ${VAR} reference:\n%s", imData)
	}
	for _, secret := range []string{"sek-ABC123", "sek-NEW-99"} {
		if strings.Contains(string(imData), secret) {
			t.Errorf("im.yaml carries plaintext %q:\n%s", secret, imData)
		}
	}
	keysData, err := os.ReadFile(KeysEnvPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(keysData), "sek-NEW-99") {
		t.Errorf("the new plaintext secret must be migrated into keys.env:\n%s", keysData)
	}
}

// A ${VAR} reference (or a cleared key) set through the setter early-returns
// without touching keys.env; the in-memory change must still be written back
// by Save(), so the vendor is marked edited on that path too.
func TestSetEndpointAPIKeyReferenceIsPersisted(t *testing.T) {
	withTestHome(t)
	tmp := t.TempDir()
	globalPath := filepath.Join(tmp, "ggcode.yaml")
	yamlText := "language: en\nvendor: acme\nendpoint: ep1\nmodel: m1\nvendors:\n  acme:\n    endpoints:\n      ep1:\n        protocol: openai\n        base_url: https://acme.example\n        api_key: sk-OLD\n        models: [m1]\n"
	if err := os.WriteFile(globalPath, []byte(yamlText), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadWithInstance(globalPath, tmp)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetEndpointAPIKey("acme", "ep1", "${ACME_EP1_KEY}", false); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	reloaded, err := LoadWithInstance(globalPath, tmp)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Vendors["acme"].Endpoints["ep1"].APIKey; got != "${ACME_EP1_KEY}" {
		t.Fatalf("endpoint api key after Save+reload = %q, want the ${VAR} reference (unexpanded: ACME_EP1_KEY is not set)", got)
	}
}
