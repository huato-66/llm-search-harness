---
name: llm-search-harness
description: Deterministic web search harness for token-efficient local LLMs. Performs zero-LLM-call search (DDG HTML with real article URLs, Google SERP fallback), full-browser page fetch via local Playwright/Chrome, coverage ranking, and extractive compression.
---

# llm-search-harness

A deterministic search harness that completes web retrieval with zero LLM calls during the search phase, designed for token-efficient local models.

## Agent Usage

For user search requests, invoke the prebuilt binary via shell (zero internal LLM calls):

```bash
PLAYWRIGHT_URL=http://127.0.0.1:3001 scripts/bin/llm_search_harness $'search\n<user query>'
```

- In bash, use ANSI-C quoting (`$'...'`) to pass a real newline (passing `"search\n..."` sends literal `\n` and falls back to modeless `search`).
- Always pass `PLAYWRIGHT_URL=http://127.0.0.1:3001` (or your configured local scraper port).
- Output is data-only. Preserve the trailing source footer (`Source: <URL>`) in your answer.
- Empty stdout + exit 0 = no results. Non-empty stderr + non-zero exit = network/service error (verify `llm-search-harness-scraper.service` is running).
- Summarization/synthesis is performed by the agent model; search, fetching, ranking, and compression are deterministic.

## Mode Contract

`argv[1]` uses the format `"mode\npayload"`. Stdout is data-only; logs go to stderr.

| Mode | Payload | Output |
|---|---|---|
| `resolve` | Search input (keyword, partial domain, or URL) | Resolved URL, or empty |
| `serp` | Search query (optional 2nd line `ddg` to switch to DDG) | `serp\n<query>` = Google SERP via Chrome (Shadow DOM expanded, `maxHtmlChars` 400KB); `serp\n<query>\nddg` = DDG HTML (`uddg=` real URLs, ads excluded). Top 5 rows as `URL\tTITLE\tSNIPPET` |
| `best` | `<query>\n<url>\t<base64-content>\n...` | Ranks pages by query coverage and returns extractive compression of the best match + source footer. Applies 3x weight to ID tokens (e.g., CVE IDs), favors official-doc section headings, and penalizes nav/footer boilerplate |
| `digest` | `<query>\n<url>\t<title>\t<snippet>\n...` | Title + snippet digest fallback when page fetching fails |
| `fetch` | URL or keyword-resolvable input | Uncompressed full text (`mainContent` -> HTML text -> `content`) + source footer. Useful for exact specs, CVE details, or official docs |
| `search` | Search input | Standalone end-to-end pipeline (`resolve` -> SERP/Playwright fetch -> `best`/`digest`) |

## Search Strategy

- Primary search source is DuckDuckGo HTML (`uddg=` real article URLs, ad rows stripped) with Google SERP (rendered via local Chrome) as fallback.
- Delivered content is ranked by query coverage and extractively compressed before being returned to the LLM.

## Components & Environment

- `scripts/llm_search_harness.go` — Harness implementation (Go stdlib only; prebuilt to `scripts/bin/llm_search_harness`)
- `scripts/keyword_mapping.json` — Optional keyword-to-URL mapping table (kept under `scripts/` to avoid skill-root routing collisions)

Environment variables:
- `PLAYWRIGHT_URL` (default: `http://playwright:3001`; set `http://127.0.0.1:3001` for local systemd service)
- `TOKEN_EFFICIENT_COMPRESS_MIN_CHARS` (default: `1200`)
- `TOKEN_EFFICIENT_MAX_SENTENCES` (default: `6`)

The local Playwright scraper runs as a `systemd --user` service (`llm-search-harness-scraper.service`) installed by `install.sh`. If the service is stopped, this skill exits non-zero with an error on stderr.
