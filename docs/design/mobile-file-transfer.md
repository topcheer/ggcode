# Mobile File Transfer (agent -> phone, any format)

`internal/tunnel/file_transfer.go`, `internal/tool/send_file_mobile.go`, `mobile/flutter/lib/core/providers/file_transfer_provider.dart`, `features/chat/message_bubble.dart`

## Problem

The phone can send images to the agent (the `images` field on user messages), but the agent had no way to deliver a file - screenshot, log, PDF, archive, any format - back to the phone.

## Transport: chunked inline over the existing encrypted channel

No relay change. Base64-in-JSON costs ~33%; with a 512 KiB raw chunk (`MobileFileChunkSize`) the encrypted envelope stays well under the relay client's 1 MiB read limit. Three server-to-client events (`internal/tunnel/protocol.go`):

```
file_offer  {file_id, filename, mime, size, sha256, chunks, caption?}
file_chunk  {file_id, index, data}   # data = base64(raw chunk)
file_done   {file_id}
```

- `file_id` is a host-generated random id scoped to the session; `sha256` covers the whole raw file and the phone verifies it before writing anything.
- Offers precede their chunks; chunks go back-to-back with a `MobileFileChunkDelay` of 50 ms between them so interactive frames (streaming text) are not starved. The frames are **unrecorded**: they are not part of the replayable projection, carry no ack semantics, and the transfer state lives only in the client's transfer notifier.
- Caps: one file, not a directory, non-empty, at most `MobileFileMaxSize` = 50 MiB - rejected locally with an explanatory message before any byte is sent.
- No retransmission: a socket drop mid-transfer leaves the client's partial state to be discarded on `snapshot_reset` / reconnect; a re-offer with the same `file_id` replaces the partial state.

## Host side

- `Broker.SendFileToMobile(ctx, path, caption)` prepares the offer (`prepareFileOffer`: stat, size caps, sha256 over the file, `SanitizeMobileFilename` strips `/`, `\` and NUL and clamps to 255 UTF-8 bytes - the base name only, never an absolute path; `sniffMobileMIME` sniffs the first 512 bytes with an extension fallback and `application/octet-stream` as the default, no allowlist), streams the chunks (`streamFileChunks`, cancellable through the context) and sends `file_done`.
- The agent reaches it through the `send_file_to_mobile` tool (`path`, optional `caption`); the result reports file id, size, chunk count and the sha256 the phone will check.

## Phone side

`connection_provider.dart` dispatches the three events to `FileTransferProvider` (`handleOffer` / `handleChunk` / `handleDone`): a preallocated buffer sized from `offer.size` (validated against the cap before allocation), a `received` index set, status `transferring -> verifying -> done | failed`; only a verified file is written (saved path kept on the entry). `chat_provider.addFileMessage` adds one bubble per `file_id` (a re-offer replaces the state, not the bubble) and `message_bubble.dart` renders the file card - icon by mime/extension, name, size, progress while transferring, and the OS share sheet on completion (share + save; iOS "Save to Files", Android Downloads). Files are never executed in-app.

## Security

- Every frame inherits the end-to-end encryption envelope; `filename` is display metadata and is never resolved as a path on the phone.
- sha256 gate: an unverified file is neither written nor surfaced.
- The 50 MiB cap and the size-validated buffer bound memory use.

## Out of scope

HTTP direct upload on the relay for larger or resumable transfers, resume across reconnects (needs relay state), and inbound arbitrary files (phone -> agent stays on the `images` field).
