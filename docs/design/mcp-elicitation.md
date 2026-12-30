# MCP elicitation (server asks the user)

Code: `internal/mcp/elicitation.go` (types, validation), `internal/mcp/client.go`
(`handleElicitation`, capability), `internal/agentruntime/mcp_elicitation.go` (handler),
wiring `internal/agentruntime/interactive_core.go` (`mcpMgr.SetElicitationHandler(...)`);
`internal/plugin/mcp_loader.go` propagates the handler to each plugin client.

## Protocol

The server sends a JSON-RPC request `elicitation/create` with either a form schema or a URL:

```json
{"method":"elicitation/create","params":{
  "message":"Deployment region?",
  "requestedSchema":{"type":"object",
    "properties":{"region":{"type":"string","enum":["us-east","eu"],"description":"Region"}},
    "required":["region"]}}}
```

The client answers `{"action":"accept","content":{...}}`, `{"action":"decline"}` or
`{"action":"cancel"}` (`ElicitationResult`). The `elicitation` capability (`form` and `url`
modes) is advertised at initialize only when a handler is registered.

## Client side (`handleElicitation`)

- No handler -> `-32601 elicitation not supported`.
- `ParseElicitationParams` + `validateElicitationParams`: form mode runs
  `ValidateElicitationSchema` - `type` must be `object` (or absent), 1..`MaxElicitationFields`
  (20) properties, each of type `string`/`number`/`integer`/`boolean`, no empty enum member,
  every `required` name present in `properties`. URL mode requires `elicitationId` and an
  `https` URL (`http` only for localhost/127.0.0.1/::1). Failures -> `-32602 invalid
  elicitation params: <err>`.
- URL mode: the `elicitationId` is tracked so the later
  `notifications/elicitation/complete` is recognised; `content` is stripped from the answer.
- The handler runs under a 5 minute timeout; an error -> `-32603 elicitation failed: <err>`.

## Runtime handler (`newMCPElicitationHandler`)

Form mode converts the schema into one `ask_user` request (one question per field, required
fields first; `enum` -> single-choice, `boolean` -> Yes/No, otherwise free text; the field
description is the prompt, the server `message` the title) and calls `AskUserTool.AskDirect`.
Without an `ask_user` tool in the registry the request fails with `ask_user tool unavailable;
cannot route MCP elicitation`. Mapping back: submitted -> `accept` with the typed content, but
`decline` if a required field is empty; cancelled with a live context -> `ErrDeferInputRequest`
(the MRTR loop queues the round as a pending answer instead of failing the tool call);
cancelled because the run is being torn down -> `cancel`; anything else -> `decline`.

URL mode asks for consent with a single-choice question (`I opened the URL and want to
continue` / `Decline`) that shows the URL and its host; `accept` only tells the server the user
consented, no data is shared.

Tests: `internal/mcp/elicitation_test.go`, `internal/agentruntime/mcp_elicitation_test.go`.
