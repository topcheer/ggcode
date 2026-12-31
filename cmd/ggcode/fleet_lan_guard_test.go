package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// fakeLanChat stands in for the lanchat tool and records the calls that got
// through to it.
type fakeLanChat struct{ calls []string }

func (f *fakeLanChat) Name() string                { return "lanchat" }
func (f *fakeLanChat) Description() string         { return "LAN chat" }
func (f *fakeLanChat) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }

func (f *fakeLanChat) Execute(_ context.Context, input json.RawMessage) (toolpkg.Result, error) {
	var in struct {
		Action string `json:"action"`
	}
	_ = json.Unmarshal(input, &in)
	f.calls = append(f.calls, in.Action)
	return toolpkg.Result{Content: "ok " + in.Action}, nil
}

func TestGuardFleetLanChatRefusesOutboundActions(t *testing.T) {
	t.Setenv("GGCODE_FLEET_LANCHAT", "")
	inner := &fakeLanChat{}
	reg := toolpkg.NewRegistry()
	if err := reg.Register(inner); err != nil {
		t.Fatal(err)
	}
	guardFleetLanChat(reg)
	got, ok := reg.Get("lanchat")
	if !ok {
		t.Fatal("the guarded tool must stay registered under its name")
	}
	if _, guarded := got.(guardedLanChat); !guarded {
		t.Fatalf("the registry's lanchat must be the guarded one, got %T", got)
	}
	ctx := context.Background()
	for _, action := range []string{"broadcast", "broadcast_all", " Broadcast "} {
		res, err := got.Execute(ctx, json.RawMessage(`{"action":"`+action+`"}`))
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		if !res.IsError || !strings.Contains(res.Content, "refused") {
			t.Errorf("%s must be refused, got %+v", action, res)
		}
	}
	if len(inner.calls) != 0 {
		t.Fatalf("no broadcast may reach the LAN chat, got %v", inner.calls)
	}
	// A seat sets its own LAN identity and writes to its team; only the wide
	// arc is refused.
	for _, action := range []string{"send", "send_team", "set_identity", "list", "history", "pending", "approve"} {
		res, err := got.Execute(ctx, json.RawMessage(`{"action":"`+action+`"}`))
		if err != nil || res.IsError || res.Content != "ok "+action {
			t.Errorf("%s must pass through, got %+v err=%v", action, res, err)
		}
	}
	if got.Description() != "LAN chat" || string(got.Parameters()) != `{"type":"object"}` {
		t.Error("the guarded tool must expose the inner tool's schema and description")
	}
}

func TestGuardFleetLanChatLiftedByEnvAndNilSafe(t *testing.T) {
	t.Setenv("GGCODE_FLEET_LANCHAT", "1")
	inner := &fakeLanChat{}
	reg := toolpkg.NewRegistry()
	_ = reg.Register(inner)
	guardFleetLanChat(reg)
	got, _ := reg.Get("lanchat")
	if _, guarded := got.(guardedLanChat); guarded {
		t.Fatal("GGCODE_FLEET_LANCHAT=1 must leave the lanchat tool alone")
	}
	if _, err := got.Execute(context.Background(), json.RawMessage(`{"action":"broadcast"}`)); err != nil {
		t.Fatal(err)
	}
	guardFleetLanChat(nil) // no registry: nothing to do
	empty := toolpkg.NewRegistry()
	guardFleetLanChat(empty) // no lanchat: nothing to do
	if names := empty.ToolNames(); len(names) != 0 {
		t.Fatalf("a registry without lanchat must stay untouched, got %v", names)
	}
}
