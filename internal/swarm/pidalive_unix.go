//go:build !windows

package swarm

// pidAlive probes a same-host process with signal 0. EPERM means the process
// exists but is owned by another user — still alive.
