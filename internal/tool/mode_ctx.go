package tool

import (
	"context"

	"github.com/topcheer/ggcode/internal/permission"
)

// SessionModeSwitcher is the part of ModeSwitcher that a tool needs to read or
// change the permission mode of the session it is running for.
type SessionModeSwitcher interface {
	Mode() permission.PermissionMode
	SetMode(mode permission.PermissionMode)
}

// modeSwitcherKey identifies the session that owns ctx, for mode lookups.
type modeSwitcherKey struct{}

// WithModeSwitcher returns a context whose permission-mode lookups resolve to
// sw. A host that serves several sessions through one Registry puts the
// session's switcher here, so switch_mode and the command tools follow the
// session that issued the call instead of whatever policy the shared tool
// object was built with. A host that runs one session per process leaves it
// unset and tools keep using their own policy or switcher.
func WithModeSwitcher(ctx context.Context, sw SessionModeSwitcher) context.Context {
	return context.WithValue(ctx, modeSwitcherKey{}, sw)
}

// ContextMode reports the permission mode of the session that owns ctx. The
// second result is false when the host did not publish a switcher for it.
func ContextMode(ctx context.Context) (permission.PermissionMode, bool) {
	sw, ok := ctx.Value(modeSwitcherKey{}).(SessionModeSwitcher)
	if !ok || sw == nil {
		return permission.SupervisedMode, false
	}
	return sw.Mode(), true
}

func contextModeSwitcher(ctx context.Context) SessionModeSwitcher {
	sw, _ := ctx.Value(modeSwitcherKey{}).(SessionModeSwitcher)
	return sw
}
