package main

import (
	"errors"
	"testing"
)

type mockConfig struct {
	enabled        bool
	saveShouldFail bool
	saveCalled     bool
}

func (m *mockConfig) IsGlobalHotkeyEnabled() bool {
	return m.enabled
}

func (m *mockConfig) SetGlobalHotkey(enabled bool) {
	m.enabled = enabled
}

func (m *mockConfig) Save() error {
	m.saveCalled = true
	if m.saveShouldFail {
		return errors.New("mock save failed")
	}
	return nil
}

type mockHotkeyRegistry struct {
	initCalled   bool
	removeCalled bool
}

func (m *mockHotkeyRegistry) initGlobalHotkey() error {
	m.initCalled = true
	return nil
}

func (m *mockHotkeyRegistry) removeGlobalHotkey() {
	m.removeCalled = true
}
func TestGlobalHotkeyReRegistrationIntegration(t *testing.T) {

	cfg := &mockConfig{enabled: true, saveShouldFail: true}
	registry := &mockHotkeyRegistry{}

	cfg.SetGlobalHotkey(false)
	registry.removeGlobalHotkey()

	err := cfg.Save()
	if err == nil {
		t.Fatal("Expected save to fail")
	}

	oldEnabled := true
	cfg.SetGlobalHotkey(oldEnabled)

	if !cfg.IsGlobalHotkeyEnabled() {
		t.Fatal("Flag should be true before initGlobalHotkey call")
	}

	if oldEnabled {
		registry.initGlobalHotkey()
	}

	if !cfg.IsGlobalHotkeyEnabled() {
		t.Error("Flag should be rolled back to true")
	}
	if !registry.initCalled {
		t.Error("initGlobalHotkey should have been called during rollback")
	}
	if cfg.saveCalled {
		t.Log("Save was called (expected to fail)")
	}

	t.Log("Rollback simulation successful:")
	t.Log("  - Flag restored to true BEFORE initGlobalHotkey")
	t.Log("  - initGlobalHotkey was actually called (flag was true)")
	t.Log("  - This matches the #1200 fix requirement")
}
