package tui2

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestMCPFormCreateEditAndValidate(t *testing.T) {
	sim := newSim(t, 108, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	configs := []MCPServerConfigInfo{}
	saved := []MCPServerConfigInfo{}
	sh := New(Options{
		App: app, SessionName: "mcp-form", Backend: &fakeBackend{},
		MCPProvider: func() []MCPInfo {
			out := make([]MCPInfo, 0, len(configs))
			for _, c := range configs {
				out = append(out, MCPInfo{Name: c.Name, Transport: c.Type, Status: "configured"})
			}
			return out
		},
		MCPConfigProvider: func() []MCPServerConfigInfo { return append([]MCPServerConfigInfo(nil), configs...) },
		OnMCPSave: func(in MCPServerConfigInfo) error {
			saved = append(saved, in)
			replaced := false
			for i := range configs {
				if configs[i].Name == in.Name {
					configs[i] = in
					replaced = true
				}
			}
			if !replaced {
				configs = append(configs, in)
			}
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/mcp")
	waitText(t, app, sim, "MCP servers")
	clickText(t, sim, app, "New server")
	waitText(t, app, sim, "New MCP server")
	uiEval(t, app, func() bool {
		sh.mcpForm.name.SetValue("demo")
		sh.mcpForm.typ.SetValue("stdio")
		sh.mcpForm.command.SetValue("npx")
		sh.mcpForm.args.SetValue("-y demo-server")
		return true
	})
	clickText(t, sim, app, "Save")
	waitForUI(t, app, "mcp created", func() bool {
		return len(saved) == 1 && saved[0].Name == "demo" && saved[0].Command == "npx" && sh.mcpForm == nil
	})
	waitText(t, app, sim, "demo")

	clickText(t, sim, app, "Edit")
	waitText(t, app, sim, "Edit MCP server")
	uiEval(t, app, func() bool {
		sh.mcpForm.command.SetValue("uvx")
		return true
	})
	clickText(t, sim, app, "Save")
	waitForUI(t, app, "mcp updated", func() bool {
		return len(saved) == 2 && saved[1].Command == "uvx" && configs[0].Command == "uvx"
	})

	clickText(t, sim, app, "New server")
	waitText(t, app, sim, "New MCP server")
	uiEval(t, app, func() bool {
		sh.mcpForm.name.SetValue("bad")
		sh.mcpForm.typ.SetValue("stdio")
		sh.mcpForm.command.SetValue("")
		return true
	})
	clickText(t, sim, app, "Save")
	waitText(t, app, sim, "Command is required")
	waitForUI(t, app, "form stays open", func() bool { return sh.mcpForm != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "form closed", func() bool { return sh.mcpForm == nil })
}
