package im

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestJSONFileBindingStore_SaveListDelete(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bindings.json")

	store, err := NewJSONFileBindingStore(path)
	if err != nil {
		t.Fatal(err)
	}

	list, err := store.ListByWorkspace("/ws1")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Error("expected empty for non-existent binding")
	}

	binding := ChannelBinding{
		Workspace: "/ws1",
		Platform:  PlatformQQ,
		Adapter:   "bot1",
		TargetID:  "user456",
	}
	if err := store.Save(binding); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(path); os.IsNotExist(err) {
		t.Error("expected bindings file to exist")
	}

	loaded, err := store.ListByWorkspace("/ws1")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 1 || loaded[0].TargetID != "user456" {
		t.Errorf("expected TargetID=user456, got %v", loaded)
	}

	all, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 {
		t.Errorf("expected 1 binding, got %d", len(all))
	}

	if err := store.Delete("/ws1", "bot1"); err != nil {
		t.Fatal(err)
	}

	loaded, _ = store.ListByWorkspace("/ws1")
	if len(loaded) != 0 {
		t.Error("expected empty after delete")
	}
}

func TestJSONFileBindingStore_BoundAtAutoSet(t *testing.T) {
	dir := t.TempDir()
	store, _ := NewJSONFileBindingStore(filepath.Join(dir, "bindings.json"))

	binding := ChannelBinding{
		Workspace: "/ws1",
		Platform:  PlatformQQ,
		Adapter:   "bot1",
	}
	store.Save(binding)

	loaded, _ := store.ListByWorkspace("/ws1")
	if len(loaded) != 1 || loaded[0].BoundAt.IsZero() {
		t.Error("expected BoundAt to be auto-set")
	}
}

func TestJSONFileBindingStore_InvalidJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bindings.json")

	os.WriteFile(path, []byte("{invalid json}"), 0o600)

	store, _ := NewJSONFileBindingStore(path)
	_, err := store.List()
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}

func TestJSONFileBindingStore_MultipleBindings(t *testing.T) {
	dir := t.TempDir()
	store, _ := NewJSONFileBindingStore(filepath.Join(dir, "bindings.json"))

	for i := 0; i < 3; i++ {
		store.Save(ChannelBinding{
			Workspace: "/ws1",
			Platform:  PlatformQQ,
			Adapter:   "bot" + string(rune('A'+i)),
			TargetID:  "target" + string(rune('A'+i)),
		})
	}

	list, _ := store.List()
	if len(list) != 3 {
		t.Errorf("expected 3 bindings, got %d", len(list))
	}

	store.Delete("/ws1", "botB")
	list, _ = store.List()
	if len(list) != 2 {
		t.Errorf("expected 2 bindings after delete, got %d", len(list))
	}
}

func TestJSONFileBindingStore_LegacyMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bindings.json")

	legacy := `{
  "/ws1": {
    "Workspace": "/ws1",
    "Platform": "qq",
    "Adapter": "qq-bot",
    "TargetID": "user1",
    "BoundAt": "2025-01-01T00:00:00Z"
  }
}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}

	store, err := NewJSONFileBindingStore(path)
	if err != nil {
		t.Fatal(err)
	}

	byAdapter, err := store.ListByAdapter("qq-bot")
	if err != nil {
		t.Fatal(err)
	}
	if len(byAdapter) != 1 || byAdapter[0].TargetID != "user1" {
		t.Errorf("expected legacy binding to migrate and be found, got %v", byAdapter)
	}
}

func TestNormalizeWorkspace(t *testing.T) {
	result := normalizeWorkspace("/test/path")
	if result == "" {
		t.Error("expected non-empty result")
	}
}

func TestDefaultBindingsPath(t *testing.T) {
	path, err := DefaultBindingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if path == "" {
		t.Error("expected non-empty path")
	}
}

func TestDefaultBindingsPath_RespectsHomeOverride(t *testing.T) {
	orig := os.Getenv("HOME")
	defer os.Setenv("HOME", orig)

	tmp := t.TempDir()
	os.Setenv("HOME", tmp)

	path, err := DefaultBindingsPath()
	if err != nil {
		t.Fatal(err)
	}
	want := tmp + "/.ggcode/im-bindings.json"
	if path != want {
		t.Errorf("DefaultBindingsPath() = %q, want %q", path, want)
	}
}

func TestDefaultBindingsPath_WriteReadUnderOverrideHome(t *testing.T) {
	orig := os.Getenv("HOME")
	defer os.Setenv("HOME", orig)

	tmp := t.TempDir()
	os.Setenv("HOME", tmp)
	os.MkdirAll(tmp+"/.ggcode", 0755)

	bindingsPath, err := DefaultBindingsPath()
	if err != nil {
		t.Fatal(err)
	}

	store, err := NewJSONFileBindingStore(bindingsPath)
	if err != nil {
		t.Fatal(err)
	}

	binding := ChannelBinding{
		Workspace: "/test/workspace",
		Platform:  "qq",
		Adapter:   "test-bot",
		TargetID:  "test-target",
		ChannelID: "test-channel",
	}

	if err := store.Save(binding); err != nil {
		t.Fatalf("Save: %v", err)
	}

	all, err := store.ListByWorkspace(binding.Workspace)
	if err != nil {
		t.Fatalf("ListByWorkspace: %v", err)
	}
	if len(all) != 1 {
		t.Fatalf("expected 1 binding, got %d", len(all))
	}
	if all[0].ChannelID != binding.ChannelID {
		t.Errorf("ChannelID = %q, want %q", all[0].ChannelID, binding.ChannelID)
	}

	data, err := os.ReadFile(tmp + "/.ggcode/im-bindings.json")
	if err != nil {
		t.Fatalf("file should exist under tmpdir: %v", err)
	}
	if len(data) == 0 {
		t.Error("bindings file is empty")
	}
}

func TestJSONFileBindingStore_ContextTokenRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bindings.json")
	store, _ := NewJSONFileBindingStore(path)

	b := ChannelBinding{
		Workspace:             "/tmp/ws",
		Platform:              PlatformWechat,
		Adapter:               "wechat",
		ChannelID:             "user-123",
		ContextToken:          "AARzJWA-test-token",
		ContextTokenUpdatedAt: time.Date(2026, 5, 3, 15, 0, 0, 0, time.Local),
		BoundAt:               time.Now(),
	}
	if err := store.Save(b); err != nil {
		t.Fatalf("Save: %v", err)
	}

	all, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(all) != 1 {
		t.Fatalf("expected 1 binding, got %d", len(all))
	}
	got := all[0]
	if got.ContextToken != "AARzJWA-test-token" {
		t.Errorf("ContextToken: got %q, want %q", got.ContextToken, "AARzJWA-test-token")
	}
	if got.ContextTokenUpdatedAt.IsZero() {
		t.Error("ContextTokenUpdatedAt should not be zero")
	}

	b.ContextToken = "NEW-TOKEN-XYZ"
	b.ContextTokenUpdatedAt = time.Now()
	if err := store.Save(b); err != nil {
		t.Fatalf("Save update: %v", err)
	}
	all, _ = store.List()
	if all[0].ContextToken != "NEW-TOKEN-XYZ" {
		t.Errorf("updated ContextToken: got %q", all[0].ContextToken)
	}
}

func TestJSONFileBindingStore_OldFileWithoutContextToken(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bindings.json")

	// A real workspace directory, keyed the way the store does: Save
	// normalizes the path (on macOS /tmp/ws resolves to /private/tmp/ws),
	// so a hard-coded "/tmp/ws" key only matched the old row while that
	// directory did not exist - with it present the old row survived next
	// to the rewritten one and the test read whichever came first.
	ws := t.TempDir()
	key := normalizeWorkspace(ws) + "\x00wechat"
	oldMap := map[string]ChannelBinding{
		key: {
			Workspace: ws,
			Platform:  PlatformWechat,
			Adapter:   "wechat",
			ChannelID: "user-123",
			BoundAt:   time.Date(2026, 5, 3, 15, 0, 0, 0, time.Local),
		},
	}
	oldJSON, _ := json.Marshal(oldMap)
	if err := os.WriteFile(path, oldJSON, 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	store, _ := NewJSONFileBindingStore(path)
	all, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(all) != 1 {
		t.Fatalf("expected 1 binding, got %d", len(all))
	}
	got := all[0]
	if got.ContextToken != "" {
		t.Errorf("ContextToken should be empty for old format, got %q", got.ContextToken)
	}
	if got.ChannelID != "user-123" {
		t.Errorf("ChannelID: got %q", got.ChannelID)
	}

	got.ContextToken = "fresh-token"
	got.ContextTokenUpdatedAt = time.Now()
	if err := store.Save(got); err != nil {
		t.Fatalf("Save with token: %v", err)
	}
	all, _ = store.List()
	if len(all) != 1 {
		t.Fatalf("after save: expected the old-format row to be rewritten in place, got %d bindings: %+v", len(all), all)
	}
	if all[0].ContextToken != "fresh-token" {
		t.Errorf("after save, ContextToken: got %q", all[0].ContextToken)
	}
	if all[0].ChannelID != "user-123" {
		t.Errorf("ChannelID preserved: got %q", all[0].ChannelID)
	}
	if all[0].Workspace != normalizeWorkspace(ws) {
		t.Errorf("Workspace normalized: got %q, want %q", all[0].Workspace, normalizeWorkspace(ws))
	}
}

func TestDefaultPairingStatePath_RespectsHomeOverride(t *testing.T) {
	orig := os.Getenv("HOME")
	defer os.Setenv("HOME", orig)

	tmp := t.TempDir()
	os.Setenv("HOME", tmp)

	path, err := DefaultPairingStatePath()
	if err != nil {
		t.Fatal(err)
	}
	want := tmp + "/.ggcode/im-pairing.json"
	if path != want {
		t.Errorf("DefaultPairingStatePath() = %q, want %q", path, want)
	}
}

func TestDefaultPCSessionStorePath_RespectsHomeOverride(t *testing.T) {
	orig := os.Getenv("HOME")
	defer os.Setenv("HOME", orig)

	tmp := t.TempDir()
	os.Setenv("HOME", tmp)

	path, err := DefaultPCSessionStorePath()
	if err != nil {
		t.Fatal(err)
	}
	want := tmp + "/.ggcode/im-pc-sessions.json"
	if path != want {
		t.Errorf("DefaultPCSessionStorePath() = %q, want %q", path, want)
	}
}
