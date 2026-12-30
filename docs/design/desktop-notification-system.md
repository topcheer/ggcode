# Desktop notifications

Code: `desktop/ggcode-desktop-wails/notifications.go` (`NotificationManager`), `agent_bridge.go`,
`app.go`; focus reporting in `frontend/src/components/Layout.tsx`; persistence in
`desktop/wailskit/desktop_config.go`. OS-level banners for a finished run, an error, an approval
request or an agent question; completion/error banners are suppressed while the window is focused
(the in-app banner shows them), approval and question banners are raised regardless of focus.

## How it works

### Focus tracking

`Layout.tsx` reports `visibilitychange`, window `blur` and `focus` through `App.SetWindowFocused(focused)`; the manager's `SetFocused` clears the unread counter when the window regains focus.

### Triggers

| Source | Event | Call |
|---|---|---|
| Home agent stream (`app.go`) | `run_done` without an error | `Notify(title, "Task completed")` |
| Home agent stream | `error` | `Notify(title, message)` |
| Home agent stream | `approval:request` / `ask_user:request` | `NotifyApprovalNeeded` (always shown) |
| Fleet bridge (`agent_bridge.go`) | a Room post from another agent that is urgent or @mentions the human | `Notify(agentTitle, one-line text)` |
| Fleet bridge | another agent's pending-approval count rises | `NotifyApprovalNeeded(agentTitle, "Approval needed: <inflight>")` once per rising edge (the home agent's approval comes from its own stream event) |

The title names the agent once the fleet has other members (`notifyTitle` / `agentTitle`). Repeats of the same title and body within 5 seconds are collapsed into the unread counter rather than re-shown.

### Platform delivery

- macOS: `osascript` displays the notification with the "Glass" sound.
- Linux: `notify-send --app-name=GGCode`.
- Windows: a PowerShell balloon tip through `System.Windows.Forms.NotifyIcon`.

### Unread badge

Banners raised while unfocused increment `unread`; `GetUnread` feeds the badge and focus resets it (`ClearUnread`).

## Configuration

Enabled by default. `App.SetNotificationsEnabled(enabled)` persists `notifications_enabled` in
`~/.ggcode/desktop-config.json` through `desktop/wailskit/desktop_config.go`;
`NotificationManager.SetEnabled` applies it live (disabling also drops queued toasts).
