# Disk space monitor

Code: `internal/agent/disk_space.go`, `disk_space_unix.go` (`syscall.Statfs`),
`disk_space_windows.go` (`GetDiskFreeSpaceEx`); called from
`internal/agent/run_stream_setup.go` at the start of every run.

`diskSpaceState.check(workingDir)` runs once per user turn (`reset()` in `run_stream_setup.go`):

- `diskUsage` -> `diskUsageOS` on the absolute workspace directory. If the stat fails
  (network FS, permissions) the check is skipped silently (`disk-space` debug log).
- Thresholds on free bytes: `diskCriticalThreshold = 500 MiB` ->
  `[disk-space] CRITICAL: only %s free on workspace volume. File writes, builds, and git
  operations will likely fail. Free up space before proceeding (clear caches, remove temp
  files, prune worktrees).`; else `diskWarnThreshold = 2 GiB` ->
  `[disk-space] Warning: %s free (%.0f%% of volume). Large file operations may fail. Consider
  cleaning up before heavy builds.`
- A result is cached for `diskCheckInterval = 2 min`: a second run inside that window reuses
  the last message (if any) without another statfs call.
- The message, if any, is added directly to the context as a `user` message (not through the
  guidance budget).

Sizes are formatted with `formatDiskSize` (`%.1f GiB`, `%.0f MiB`, `%.0f KiB`, `%d B`).
No configuration.
