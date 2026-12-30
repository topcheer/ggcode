# MCP elicitation (server asks the user)

Code: `internal/mcp/elicitation.go` (types, validation), `internal/mcp/client.go`
(`handleElicitation`, capability), `internal/agentruntime/mcp_elicitation.go` (handler), wiring
`internal/agentruntime/interactive_core.go` (`mcpMgr.SetElicitationHandler(...)`); propagated
to each plugin client by `internal/plugin/mcp_loader.go`.

## Protocol

JSON-RPC request `elicitation/create` with a form schema or a URL:

```json
{"method":"elicitation/create","params":{
  "message":"Deployment region?",
  "requestedSchema":{"type":"object",
    "properties":{"region":{"type":"string","enum":["us-east","eu"],"description":"Region"}},
    "required":["region"]}}}
```

Answer: `{"action":"accept","content":{...}}`, `{"action":"decline"}` or `{"action":"cancel"}`.
The `elicitation` capability (`form` and `url` modes) is advertised at initialize only when a
handler is registered.

## Client side (`handleElicitation`)

- No handler -> `-32601 elicitation not supported`; invalid params -> `-32602 invalid
  elicitation params: <err>`; handler error -> `-32603 elicitation failed: <err>` (5 min timeout).
- Form validation (`ValidateElicitationSchema`): `type` `object` or absent, 1..`MaxElicitationFields`
  (20) properties of type `string`/`number`/`integer`/`boolean`, no empty enum member, every
  `required` name in `properties`. URL mode requires `elicitationId` and an `https` URL (`http`
  only for localhost/127.0.0.1/::1); the id is tracked so `notifications/elicitation/complete`
  is recognised and `content` is stripped from the answer.

## Runtime handler (`newMCPElicitationHandler`)

Form mode builds one `ask_user` request (one question per field, required fields first;
`enum` -> single-choice, `boolean` -> Yes/No, else free text; field description = prompt,
server `message` = title) and calls `AskUserTool.AskDirect`. Without an `ask_user` tool:
`ask_user tool unavailable; cannot route MCP elicitation`. Mapping back: submitted -> `accept`
with the typed content, or `decline` when a required field is empty; cancelled with a live
context -> `ErrDeferInputRequest` (the MRTR loop queues the round as a pending answer instead
of failing the tool call); cancelled during teardown -> `cancel`; otherwise `decline`.

URL mode asks for consent with one single-choice question (`I opened the URL and want to
continue` / `Decline`) showing the URL and its host; `accept` only signals consent, no data is
shared.

Tests: `internal/mcp/elicitation_test.go`, `internal/agentruntime/mcp_elicitation_test.go`.
