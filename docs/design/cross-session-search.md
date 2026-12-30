# Cross-session content search

Code: `internal/session/search.go` (`JSONLStore.SearchSessions`), TUI panel
`internal/tui2/search_sessions.go` (`/search`), bridge `cmd/ggcode/tui2_open.go`
(`SessionSearch` provider), LAN seat variant `cmd/ggcode/peer_seat.go`
(`searchSessionsForWorkspace`).

## Store side

`SearchSessions(query, maxResults)`:

- Trims and lowercases the query; an empty query returns nothing.
- Loads the session index, newest first, and streams every session's JSONL file line by line
  with a bounded reader (lines over 10 MB are skipped and counted in a `session` debug log).
- A line is a hit when its lowercased text contains the needle; `searchJSONLLine` then extracts
  the record's text blocks and returns a `SearchResult{SessionID, Title, Role, Snippet,
  Timestamp}` per matching record. `makeSnippet` centres ~200 characters on the match
  (`...` on both cut sides, newlines flattened).
- Results are sorted by timestamp descending and cut to `maxResults` (<= 0 = unlimited).

There is no index and no relevance scoring; each search re-reads the store.

## TUI side (`/search [query]`)

`OpenSessionSearch` opens a list panel (`Search sessions`, min 2 characters). For a new query
it calls the `SessionSearch` provider off the UI thread (`safego.Go`), caches the hits per
query, and shows `Searching sessions…` until they arrive. Each row shows title, role badge,
local timestamp (`2006-01-02 15:04`) and snippet; `Enter` / "Open session" switches to that
session. Without a provider (`SessionSearch == nil`) the panel reports `Session search is
unavailable in this session.`

`cmd/ggcode/tui2_open.go` implements the provider with `SearchSessions(query, 80)`;
`peer_seat.go` asks for `limit*4` hits and keeps only sessions whose workspace matches the
seat's workspace.
