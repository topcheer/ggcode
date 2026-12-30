# Web tools: `web_search` and `web_fetch`

The built-in web tools are scrapers, not APIs: `web_search` reads a search engine's result page and `web_fetch` downloads a page and reduces it to text. Both run on the user's machine (same proxies, firewalls and rate-limited IPs the user sees), so they are built to **fail visibly and fall back**: `web_search` tries several engines in order and keeps the answer whose results match the query; `web_fetch` tries a browser-like identity first, falls back to an honest tool identity, decodes the charset and explains anti-bot walls and JavaScript-only pages instead of returning garbage. Debug categories: `websearch` / `webfetch` (`/debug` or `GGCODE_DEBUG=1`), one line per backend or HTTP attempt.

## `web_search`

Order: cache (10 min) -> DuckDuckGo HTML -> Bing -> 360 Search; a backend is skipped on a challenge, an error or weak results, and the first set covering at least 40% of the query terms is returned.

| Mechanism | What it does |
|-----------|--------------|
| Backend chain | DuckDuckGo (`html.duckduckgo.com`) first (best snippets, but rate-limits an IP after a burst with HTTP 202 + CAPTCHA), then Bing (serves unrelated "decoy" pages to cookie-less traffic from some regions), then 360 Search (`so.com`, reachable from mainland China, organic results for technical queries) |
| Circuit breaker | A backend that challenged or errored is skipped for 1 min, doubling to 30 min; one success resets it |
| Relevance gate | Results are scored by query-term coverage (title hits weigh 3x snippet hits; Han bigrams for CJK); at least 40% returns immediately, otherwise the next backend is tried and the best set wins - filters Bing's decoy SERPs and oneboxes |
| Engine-self links | Results pointing into `duckduckgo.com`, `bing.com`, `so.com`, `baidu.com` (ads, image/translate oneboxes, redirect helpers) are discarded |
| Cache | The chosen result set is cached per query for 10 minutes (64 entries) |
| Result count | `max_results` defaults to 5, capped at 10 |
| Headers | Desktop-Chrome `User-Agent`, `Accept`, `Accept-Language` chosen from the query script (`zh-CN` for CJK; Bing also gets `mkt=zh-CN`) |
| Domain filters | `allowed_domains` / `blocked_domains` are applied after fetching (3x results fetched when a filter is present) and match the host and its subdomains |

The parsers key on the stable result container (`div.result` / `li.b_algo` / `li.res-list`), unwrap click-tracking redirects (`bing.com/ck/a?u=a1<base64url>`, `data-mdurl` on 360) and treat an empty parse as "this engine did not answer". Quality hints are appended to the output: `[search-quality] best result matches only N% of query terms` (every backend answered weakly - rephrase), `[search-degraded] web_search has returned empty results for N consecutive queries` (after 3 backend-level empties the engines are probably rate-limiting; use `web_fetch` on known URLs), `Search backends are rate-limited right now` (every backend in cooldown).

## `web_fetch`

| Behaviour | Detail |
|-----------|--------|
| Two identities | A desktop-Chrome `User-Agent` first; on 403/406 one retry with `ggcode/1.0 (web fetch tool; +https://github.com/topcheer/ggcode)` (some WAFs 403 a "Chrome" UA without a browser TLS fingerprint). The identity that worked is remembered per host for 10 minutes |
| Charset | A declared `charset` wins; otherwise valid UTF-8 passes; otherwise `golang.org/x/net/html/charset` sniffs the BOM / `<meta charset>`; when still uncertain the body is tried as GBK and kept if it decodes to mostly Han characters. Invalid UTF-8 is replaced, never passed through |
| Non-HTML bodies | `application/json`, `text/plain`, `text/markdown`, XML feeds, YAML and the like are returned byte-for-byte |
| HTML | All `<article>` blocks are joined, falling back to `<main>`, `role="main"` and common content ids; `<pre>` blocks are restored verbatim; capped at 20000 characters |
| JavaScript-only pages | A 200 HTML page with fewer than 300 characters and SPA markers (`id="root"`, `id="__next"`, `<noscript>`, "requires JavaScript") is reported as such, pointing at the `browser` tool |
| Anti-bot walls | 403/429/503/202 with Cloudflare "Just a moment", DuckDuckGo "anomaly", captcha or "unusual traffic" markers get a `[blocked]` note; any non-200 is an error with status, final URL and stripped body |
| Binaries | PDF, images and other binaries are an error naming the content type and suggesting `run_command` + `read_file` |
| Transient faults | One retry on connection reset / EOF / TLS handshake timeout; never on a client timeout or after the caller cancelled |
| Timeouts | The agent's adaptive deadline governs (web category: 120 s, growing with observed latency); calls without a deadline use a fixed 45 s client timeout |
| SSRF guard | Private/internal addresses are rejected on the initial URL, on redirects and at dial time (DNS answers checked, the connection pinned to a public IP); only `http`/`https` URLs are accepted |

## When to use what

- Looking for URLs: `web_search`, then `web_fetch` the best hits. Known URL: `web_fetch` directly.
- Login walls, JavaScript apps, anti-bot challenges: the `browser` tool (real Chrome); `web_fetch` says when it hits one.
- PDFs / Office documents: download with `run_command` (`curl -L -o file URL`) and read with `read_file`, which parses them.

Provider-hosted search (`web_search` on Anthropic / OpenAI / Gemini) is a different feature: [providers.md](providers.md).
