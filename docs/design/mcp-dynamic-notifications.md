# MCP server notifications and capability gating

Code: `internal/mcp/client.go` (`processNotification`, `ServerCaps`, cache invalidation in
`cacheable.go`), consumer `internal/plugin/mcp_loader.go` (`MCPPlugin.setupNotificationHandler`).

## Client side

The read loop hands every incoming `*Notification` to `processNotification`:

1. `notifications/elicitation/complete` -> `handleElicitationComplete` (tracked URL
   elicitations only).
2. Subscription notifications (`notifications/resources/updated`) are routed to subscribers
   (`routeSubscriptionNotification`, `SubscribeResource` / `UnsubscribeResource`).
3. `cacheInvalidateForNotification` drops the cached `tools/list`, `prompts/list`,
   `resources/list`, `resources/templates/list` result for the matching `*_list_changed`
   method and the single cached resource for `resources/updated`.
4. If a handler is registered (`SetNotificationHandler`), the notification is queued to a
   bounded channel drained by one goroutine (`mcp.client.notifications`); a full queue drops
   the notification with a `mcp-notif` debug log. Without a handler it is dropped.

`ServerCaps` records what the server declared at initialize: `Tools`, `Resources`, `Prompts`,
`Tasks`, `Logging`, `Completions`. Helpers gate optional requests: `HasToolsListChanged()`
(server will send `tools/list_changed`), `HasLogging()` (`logging/setLevel` allowed),
`HasResourceSubscribe()` (`resources/subscribe` allowed), `HasCompletion()`.

The client always declares `roots.listChanged: true` and `tasks`; `sampling` (with tool
support) and `elicitation` (form + URL) are declared only when the corresponding handler is
registered (`clientCapsLocked`, `internal/mcp/discover.go`).

## Plugin side

`setupNotificationHandler(client)` registers the handler every `MCPPlugin` client uses:

| Method | Action |
|---|---|
| `notifications/tools/list_changed` | `refreshTools(client)` - re-lists tools (10 s timeout), rebuilds the adapter, re-registers; errors are returned to the caller, not swallowed |
| `notifications/resources/list_changed` | `refreshResources(client)` |
| `notifications/resources/updated` | `markResourceUpdatedFromParams` (freshness stamp for subscribe-on-read) |
| `notifications/prompts/list_changed` | logged only |
| `notifications/message` | forwarded to the `mcp-log` debug category with `level=` and `data=` |
| `notifications/progress` | logged under `mcp-notif` |
| anything else | logged as `unhandled notification` |

Server-to-client requests (`sampling/createMessage`, `elicitation/create`) are a separate path:
see [mcp-sampling.md](mcp-sampling.md) and [mcp-elicitation.md](mcp-elicitation.md).
