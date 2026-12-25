//go:build integration_local

package a2a

import (
	"net/http/httptest"
	"testing"
)

func TestInstanceDisplayName(t *testing.T) {
	tests := []struct {
		endpoint  string
		workspace string
		expected  string
	}{
		{"127.0.0.1:12345", "/Users/dev/projects/order-service", "order-service:12345"},
		{"127.0.0.1:54321", "/Users/dev/projects/order-service", "order-service:54321"},
		{"10.0.0.1:8080", "/home/user/gateway", "gateway:8080"},
		// #5617: scheme-full endpoints (Server.Endpoint / mDNS discovery
		// form) must still derive name:port instead of degrading to the bare
		// project name.
		{"http://10.0.0.1:8080", "/home/user/gateway", "gateway:8080"},
		{"https://10.0.0.1:8443/", "/home/user/gateway", "gateway:8443"},
		{"invalid", "/path/to/project", "project"},
		{"", "/path/to/project", "project"},
	}

	for _, tt := range tests {
		inst := InstanceInfo{Workspace: tt.workspace, Endpoint: tt.endpoint}
		got := inst.DisplayName()
		if got != tt.expected {
			t.Errorf("DisplayName(%q, %q) = %q, want %q", tt.workspace, tt.endpoint, got, tt.expected)
		}
	}
}

func TestDiscoverMergesAndDeduplicates(t *testing.T) {
	r := &Registry{}
	r.selfID = "self-id"
	r.selfInfo = &InstanceInfo{ID: "self-id", Endpoint: "127.0.0.1:11111"}

	instances, err := r.Discover()
	if err != nil {
		t.Fatal(err)
	}
	for _, inst := range instances {
		if inst.ID == "self-id" {
			t.Error("should not include self")
		}
	}
}

func TestMDNSAlwaysEnabled(t *testing.T) {
	r, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}

	if r.mdnsSvc == nil {
		t.Error("mdnsSvc should not be nil (always enabled)")
	}
}

func TestAuthenticateMultipleAPIKeys(t *testing.T) {
	srv := &Server{
		apiKeys: []string{"key-alpha", "key-beta", "key-gamma"},
	}

	tests := []struct {
		key      string
		expected bool
	}{
		{"key-alpha", true},
		{"key-beta", true},
		{"key-gamma", true},
		{"key-delta", false},
		{"", false},
		{"key-alpha-extra", false},
	}

	for _, tt := range tests {
		r := httptest.NewRequest("POST", "/", nil)
		if tt.key != "" {
			r.Header.Set("X-API-Key", tt.key)
		}
		got, _ := srv.authenticateRequest(r)
		if got != tt.expected {
			t.Errorf("key=%q expected=%v got=%v", tt.key, tt.expected, got)
		}
	}
}

func TestAuthenticateMergedAPIKeyAndAPIKeys(t *testing.T) {
	srv := &Server{
		apiKeys: []string{"new-key-1", "new-key-2", "legacy-key"},
	}

	for _, key := range []string{"legacy-key", "new-key-1", "new-key-2"} {
		r := httptest.NewRequest("POST", "/", nil)
		r.Header.Set("X-API-Key", key)
		if ok, _ := srv.authenticateRequest(r); !ok {
			t.Errorf("key=%q should authenticate", key)
		}
	}

	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set("X-API-Key", "wrong")
	if ok, _ := srv.authenticateRequest(r); ok {
		t.Error("wrong key should not authenticate")
	}
}

func TestAuthenticateNoKeys(t *testing.T) {
	srv := &Server{
		apiKeys: nil,
	}

	r := httptest.NewRequest("POST", "/", nil)
	r.RemoteAddr = "127.0.0.1:12345"
	if ok, _ := srv.authenticateRequest(r); !ok {
		t.Error("no auth configured should allow localhost")
	}

	r2 := httptest.NewRequest("POST", "/", nil)
	r2.RemoteAddr = "192.168.1.100:12345"
	if ok, _ := srv.authenticateRequest(r2); !ok {
		t.Error("no auth configured should allow remote (always-on A2A)")
	}
}

func TestAuthenticateSingleKey(t *testing.T) {
	srv := &Server{
		apiKeys: []string{"only-key"},
	}

	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set("X-API-Key", "only-key")
	if ok, _ := srv.authenticateRequest(r); !ok {
		t.Error("single key should authenticate")
	}

	r2 := httptest.NewRequest("POST", "/", nil)
	r2.Header.Set("X-API-Key", "wrong")
	if ok, _ := srv.authenticateRequest(r2); ok {
		t.Error("wrong key should not authenticate")
	}
}
