package checkpoint

import "context"

type managerKey struct{}

// WithManager returns ctx carrying m, the checkpoint manager of the agent
// whose tool call is executing. The write tools record each change in that
// manager (tool.CheckpointSaver reads it back), so undo_edit lists and
// reverts only the edits of the agent that made them. The manager used to be
// closed over by a process-global pre-write hook: with a home agent and N
// seats in one process, every write by ANY agent landed in 1+N managers and
// a seat could list and undo the home's or another seat's edits, even across
// workspaces.
func WithManager(ctx context.Context, m *Manager) context.Context {
	return context.WithValue(ctx, managerKey{}, m)
}

// ManagerFromContext returns the acting agent's checkpoint manager, or nil
// when ctx does not carry one - a write outside an agent turn (a test, a
// script) records nothing, by design: there is no global manager to fall
// back to.
func ManagerFromContext(ctx context.Context) *Manager {
	m, _ := ctx.Value(managerKey{}).(*Manager)
	return m
}
