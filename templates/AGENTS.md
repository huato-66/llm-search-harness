# Workspace Instructions (Auto-injected into all sessions in this workspace)
#
# NOTE: Before using this file, edit the binary path and PLAYWRIGHT_URL below
# to match your actual agent skills directory and configured scraper port.

## Search Routing (Prioritize `llm-search-harness`)

- For web research, fact-checking, documentation lookup, and article search, **prefer the `llm-search-harness` skill** over built-in `web_search`:
  `PLAYWRIGHT_URL=http://127.0.0.1:3001 skills/llm-search-harness/scripts/bin/llm_search_harness $'search\n<query>'`
  (Zero LLM calls during retrieval, compressed output with coverage ranking and source footer, ~6–9s wall time.)
- Use built-in `web_search` / `web_fetch` only when:
  1. `llm-search-harness` fails or returns empty output (briefly note why it fell back).
  2. Minute-by-minute real-time info (breaking news, stock prices, weather) is needed where SERP snippets suffice.
  3. The user explicitly asks to use the built-in search tool.
- If the compressed output lacks details, do not re-search — fetch the full text of the target URL directly with the `fetch` subcommand:
  `PLAYWRIGHT_URL=http://127.0.0.1:3001 skills/llm-search-harness/scripts/bin/llm_search_harness $'fetch\n<URL>'`
- Apply the same routing for both English and non-English queries (DDG primary, Google SERP fallback).
