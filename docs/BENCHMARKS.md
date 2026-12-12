# Benchmarks & Anti-Bot / SPA Verification Notes

Measured on Linux with a local LLM agent runtime, local Google Chrome, and `scrape-server.mjs` listening on `127.0.0.1:3001`.

---

## 1. Token Consumption & Latency (A/B Comparison)

Four queries (3 English, 1 non-English) were measured comparing:

- **A (`llm-search-harness`)**: Output of the `search` subcommand (resolve → SERP → fetch → coverage ranking → extractive compression + source footer).
- **B (Standard LLM Search Flow)**: Top-5 SERP snippets + full text of top-2 pages (the payload an agent typically ingests across multiple turns).

| Query | A: Time | A: Output | B: SERP | B: Full Text ×2 | B: Total | Compression |
|---|---:|---:|---:|---:|---:|---:|
| `how to fix git detached head` | 7.8s | 1,109 B | 1,262 B | 8,885 B | 10,147 B | **9.1x** |
| `ffmpeg convert mp4 to gif quality` | 7.3s | 1,073 B | 1,168 B | 13,619 B | 14,787 B | **13.8x** |
| `Mount Everest height in meters` | 8.7s | 2,230 B | 1,172 B | 8,492 B | 9,664 B | **4.3x** |
| `systemd timer OnCalendar usage` (non-English query) | 5.9s | 500 B | 1,445 B | 61,436 B | 62,881 B | **125.8x** |

- Source footer present: **4/4**
- LLM calls during retrieval: **0** (the 5.9–8.7s wall time is pure I/O)

---

## 2. Difficult-Site Archetypes (8-Archetype Matrix)

Tested across representative public web archetypes (specific domains omitted):

| Site Archetype | Raw HTTP (`curl`) | Built-in `web_fetch` (No JS) | `llm-search-harness` (Chrome) |
|---|---|---|---|
| Static encyclopedia (control) | 200 / ~493 KB | — | ✅ 46.5 KB extracted |
| Tech blog `/search` (SPA / XHR list) | Empty shell | 200, empty shell | ✅ 3,272 chars (50 items via `networkidle`) |
| Publishing platform article (SSR) | 200 (SSR) | 200 | ✅ 25.9 KB extracted |
| News site (SSR article) | 200 / ~747 KB | ✅ Full text | ✅ 16.2 KB extracted |
| JS-gated SERP (`enablejs` wall) | JS wall | 200, empty shell | ✅ 5 results (1.8s) |
| E-commerce search (bot wall) | ❌ 503 | 200 (title only verified) | ✅ 25–32 KB (listings rendered) |
| Video platform (JS app) | 1.5 MB (buried JSON) | ❌ Empty | ✅ 3.8 KB rendered text |
| Discussion forum (CAPTCHA wall) | 8.4 KB shell | Empty shell | ✅ 2.6–2.9 KB posts (`locale: en-US` + reload retry) |
| Social network (post / timeline) | Empty shell | Profile meta only | Single post ✅ 549 B / Timeline behind login wall |

---

## 3. Key Playwright Mitigations

### 3.1 `networkidle` Wait for SPA Rendering (8s Cap)
Extracting immediately after `domcontentloaded` left XHR-rendered search pages as empty shells (33 chars). Inserting `waitForLoadState("networkidle", { timeout: 8000 })` (with graceful fallback on timeout) increased extracted content on an SPA search page from **33 chars to 3,272 chars** (+1.3s overhead).

### 3.2 Explicit `locale: "en-US"` + Challenge Reload Retry
Running headless Chrome with a non-English system locale triggered CAPTCHA interstitials consistently on a major discussion forum (6/6 runs).

- Setting `locale: "en-US"` on the Playwright browser context reduced challenge frequency sharply in A/B testing (6/6 → 0/2).
- As a fallback, if extracted text is under 600 chars and matches CAPTCHA/challenge markers (`reCAPTCHA`, `Turnstile`, `hCaptcha`, or challenge phrases), `scrape-server.mjs` performs a single `page.reload()` + `networkidle` retry. This recovered real post content even when a non-English locale was forced.

---

## 4. Role Split vs. Built-in `web_search`

| Aspect | `llm-search-harness` | Built-in `web_search` / `web_fetch` |
|---|---|---|
| Flow | Single call: SERP → fetch → rank → compress | Multi-turn: SERP snippets → LLM → `web_fetch` × N |
| LLM calls (retrieval) | **0** | Multiple turns |
| Payload size | ~0.5–2.2 KB (with source footer) | ~9.7–62.9 KB (raw snippets + full pages) |
| JS-required pages & JS-gated SERPs | ✅ Supported | ❌ No JS execution |
| Session cache | None | Session cache (if supported by host) |

They complement each other cleanly: use `llm-search-harness` as the primary research path and keep any built-in `web_search` as a fast fallback for outages or minute-by-minute snippets (configured via `templates/AGENTS.md`).
