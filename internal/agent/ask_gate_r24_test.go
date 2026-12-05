package agent

import (
	"encoding/json"

	"github.com/topcheer/ggcode/internal/permission"
)

type stubAskPolicy struct{ mode permission.PermissionMode }

func (p *stubAskPolicy) Check(toolName string, input json.RawMessage) (permission.Decision, error) {
	return permission.Ask, nil
}
func (p *stubAskPolicy) Mode() permission.PermissionMode        { return p.mode }
func (p *stubAskPolicy) IsDangerous(command string) bool        { return false }
func (p *stubAskPolicy) AllowedPath(path string) bool           { return true }
func (p *stubAskPolicy) AllowedPathForTool(n, path string) bool { return true }
func (p *stubAskPolicy) AllowCommandPattern(pattern string)     {}
func (p *stubAskPolicy) BlocksAutoApprove(toolName string, input json.RawMessage) bool {
	return false
}
func (p *stubAskPolicy) SetOverride(toolName string, decision permission.Decision) {}
