package main

import (
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

func TestOpenTUIMCPConversionAndActionHelpers(t *testing.T) {
	if got := openTUIMCPInfos(nil); got != nil {
		t.Fatalf("nil MCP manager should yield nil infos, got %+v", got)
	}
	if err := openTUIMCPAction(nil, "/tmp", "reconnect", "x"); err == nil {
		t.Fatal("expected error for nil MCP manager")
	}
	if err := openTUIMCPAction(nil, "/tmp", "bogus", "x"); err == nil {
		t.Fatal("expected error for unknown action")
	}
}

func TestOpenTUIIMInfosFromConfigAndActionValidation(t *testing.T) {
	cfg := &config.Config{}
	cfg.IM.Adapters = map[string]config.IMAdapterConfig{
		"telegram": {Enabled: true, Platform: "telegram"},
		"slack":    {Enabled: false, Platform: "slack"},
	}
	infos := openTUIIMInfos(cfg, nil)
	if len(infos) != 2 {
		t.Fatalf("IM infos = %+v", infos)
	}
	if infos[0].Name != "slack" || infos[0].Enabled || !infos[0].Disabled {
		t.Fatalf("slack info = %+v", infos[0])
	}
	if infos[1].Name != "telegram" || !infos[1].Enabled || infos[1].Disabled || infos[1].Platform != "telegram" {
		t.Fatalf("telegram info = %+v", infos[1])
	}
	if err := openTUIIMAction(cfg, nil, "bogus", "telegram"); err == nil {
		t.Fatal("expected error for unknown IM action")
	}
	if err := openTUIIMAction(cfg, nil, "mute", "telegram"); err == nil {
		t.Fatal("expected error for mute without IM runtime")
	}
}
