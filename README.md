# llm-search-harness

> [!WARNING]
> **Alpha / Vibe-Coded Hobby Project by a Non-Programmer — No Support Provided**
> This repository is an early alpha-stage personal project created by a **non-programmer via AI-assisted "vibe coding"** for local testing and experimentation. It will **not** work out-of-the-box for every setup without editing paths and config files for your environment (see [Files You Need to Configure](#files-you-need-to-configure)). Provided **as-is** with no warranty and no support.

A deterministic web search and content extraction harness for local LLM agents — **no API keys, zero LLM calls during search, and 4.3x–125.8x token reduction**.

By combining a local Google Chrome instance (driven via `playwright-core` and managed by `systemd --user`) with a single-binary Go pipeline, `llm-search-harness` upgrades local agent search accuracy and token efficiency **non-invasively** through standard skill directories and `AGENTS.md` routing.

## Why This Exists

In local LLM setups without paid search API keys, lightweight built-in HTTP search/fetch hits two major bottlenecks:

1. **JS-rendered pages (SPAs) return empty shells**: JS-gated search results, SPA search pages, video platforms, e-commerce listings, and similar dynamic pages often fail without a real browser engine.
2. **Context window bloat**: Multi-turn search loops (SERP snippets → LLM reasoning → raw HTML fetches → synthesis) flood local models with tens of kilobytes of boilerplate.

`llm-search-harness` collapses the entire retrieval phase into **one deterministic command execution (zero LLM calls)**.

## Key Features

- **Zero-LLM-Call Search Pipeline**: A single Go binary runs `resolve` → DuckDuckGo HTML (real URL extraction via `uddg=`, ads filtered) → Google SERP fallback → top-page fetch → query-coverage ranking → extractive compression → source footer.
- **Measured Token Compression**: Reduces search payload size by **4.3x to 125.8x** compared to a standard SERP + top-2 full-text flow.
- **Battle-Tested SPA & Anti-Bot Tuning**:
  - `networkidle` wait (8s cap with graceful fallback) to capture XHR/SPA-rendered results.
  - Shadow DOM expansion, explicit `locale: "en-US"`, and a single automatic `reload` retry on bot-challenge detection to improve reliability on JS-gated and CAPTCHA-protected pages.
- **Non-Invasive Agent Integration**: Managed via two `systemd --user` units (resident scraper + login skill sync) and `AGENTS.md` routing instructions — survives host app updates untouched.
- **Minimal Dependencies**: Go standard library only (no `go.mod` required) and `playwright-core` only on Node.js (no `npx playwright install` needed; uses your local Chrome/Chromium).

## Benchmark Highlights

A/B comparison across 4 test queries (see [`docs/BENCHMARKS.md`](docs/BENCHMARKS.md) for full details and anti-bot test results):

| Query | `llm-search-harness` Output | Standard Flow (SERP + 2 Full Pages) | Compression Ratio | Wall Time |
|---|---:|---:|---:|---:|
| `how to fix git detached head` | 1,109 B | 10,147 B | **9.1x** | 7.8s |
| `ffmpeg convert mp4 to gif quality` | 1,073 B | 14,787 B | **13.8x** | 7.3s |
| `Mount Everest height in meters` | 2,230 B | 9,664 B | **4.3x** | 8.7s |
| `systemd timer OnCalendar usage` (non-English query) | 500 B | 62,881 B | **125.8x** | 5.9s |

## Architecture

```text
OS Login (systemd --user)
  ├── llm-search-harness-sync.service      (oneshot: skill-src -> $AGENT_SKILLS_DIR)
  └── llm-search-harness-scraper.service   (daemon: 127.0.0.1:3001 /scrape via playwright-core + Chrome)
          ▲
          │ HTTP POST /scrape
Local LLM Agent (prioritizes llm-search-harness via AGENTS.md)
  └── llm_search_harness (Go binary: DDG/Google SERP -> fetch -> rank -> compress + source)
```

## Requirements

- **OS**: Linux with `systemd --user`
- **Node.js**: v20+
- **Go**: v1.21+ (only needed for initial build; stdlib only)
- **Google Chrome / Chromium**: System-installed or portable Chrome binary

## Files You Need to Configure

This repository contains generic defaults and placeholders, so it **will likely not work as-is** until you adapt the following files to your machine and agent runtime:

| File | Required? | What to Edit / Verify |
|---|---|---|
| `~/.local/share/llm-search-harness/services.env` (template: `services.env.example`) | **Required** | Set absolute paths for `PLAYWRIGHT_CHROME_EXECUTABLE` (your Chrome/Chromium binary), `PLAYWRIGHT_CORE_PATH`, and `AGENT_SKILLS_DIR` (the actual skills directory read by your LLM agent). **Note:** `systemd` `EnvironmentFile=` does **not** expand `$HOME` — always write literal absolute paths (e.g., `/home/youruser/...`). If port `3001` is already in use, change `PORT`. |
| `templates/AGENTS.md` (copied to your workspace root) | **Required for agent routing** | Update the binary path (`skills/llm-search-harness/scripts/bin/llm_search_harness`) to match where your agent actually stores and executes skills, and match `PLAYWRIGHT_URL` if you changed `PORT`. If your agent uses a different instruction filename (e.g., `CLAUDE.md` or a system prompt), copy the rules there instead. |
| `systemd/llm-search-harness-scraper.service.in` | **Only if installing manually** | `install.sh` automatically replaces `@NODE_BIN@` with your detected `node` path. If you copy the unit file manually, replace `@NODE_BIN@` with the absolute path to `node` (v20+). |
| `skill/SKILL.md` | **Optional / Agent-dependent** | Adjust the frontmatter format, binary path, or `PLAYWRIGHT_URL` if your agent runtime uses a different skill schema or custom port. |
| `skill/scripts/keyword_mapping.json` | **Optional** | Ships with dummy `example.com` / `example.org` shortcuts only. Replace them with your own shortcuts or set `"keywords": {}` to disable direct keyword resolution. |

## Quick Start

```bash
git clone <your-repo-url> llm-search-harness
cd llm-search-harness
```

Pass `AGENT_SKILLS_DIR` (the skills directory used by your local LLM agent) and, if needed, `PLAYWRIGHT_CHROME_EXECUTABLE` / `NODE_BIN` / `GO_BIN` when running `install.sh`:

```bash
AGENT_SKILLS_DIR="$HOME/path/to/your-agent/skills/llm-search-harness" ./install.sh
```

`install.sh` attempts to:
1. Detect `node`, `go`, and `google-chrome` / `chromium`
2. Install `playwright-core` (`npm install --omit=dev`)
3. Build the `llm_search_harness` Go binary
4. Install runtime files to `~/.local/share/llm-search-harness/` and generate `services.env` with resolved absolute paths
5. Enable and start the two `systemd --user` units (`llm-search-harness-sync.service` and `llm-search-harness-scraper.service`)
6. Sync the skill into `$AGENT_SKILLS_DIR` (default placeholder: `~/.agents/skills/llm-search-harness/`)

After `install.sh` finishes, **review `~/.local/share/llm-search-harness/services.env`** to confirm all detected paths are correct for your machine.

### Workspace Routing Instructions

Copy `templates/AGENTS.md` into your agent workspace root and **edit the binary path inside it** to match your setup:

```bash
cp templates/AGENTS.md /path/to/your/workspace/AGENTS.md
```

### Verify Installation

```bash
# 1. Check scraper daemon health (expects "ok")
curl -s http://127.0.0.1:3001/

# 2. Run an end-to-end search
PLAYWRIGHT_URL=http://127.0.0.1:3001 \
  "$HOME/.local/share/llm-search-harness/skill-src/scripts/bin/llm_search_harness" \
  $'search\nsystemd timer OnCalendar'

# 3. Fetch a single page (uncompressed full text)
PLAYWRIGHT_URL=http://127.0.0.1:3001 \
  "$HOME/.local/share/llm-search-harness/skill-src/scripts/bin/llm_search_harness" \
  $'fetch\nhttps://example.com/' | head -c 200
```

## Configuration

Edit `~/.local/share/llm-search-harness/services.env` (using literal absolute paths, not `$HOME`) and restart the service (`systemctl --user restart llm-search-harness-scraper.service`):

| Variable | Default | Description |
|---|---|---|
| `PORT` | `3001` | Local HTTP port (`127.0.0.1` only) |
| `PLAYWRIGHT_CHROME_EXECUTABLE` | Auto-detected | Absolute path to Chrome / Chromium executable |
| `PLAYWRIGHT_BROWSER_CHANNEL` | `chromium` | Fallback Playwright browser channel if executable is unset |
| `AGENT_SKILLS_DIR` | `~/.agents/skills/llm-search-harness` | Target directory synced by `llm-search-harness-sync.service` (edit to match your agent) |
| `SCRAPE_LOCALE` | `en-US` | Browser context locale (`en-US` recommended to reduce bot challenges) |
| `SCRAPE_NETWORKIDLE_MS` | `8000` | Max `networkidle` wait in milliseconds (`0` disables) |

To keep the scraper running even when not logged in:

```bash
loginctl enable-linger "$USER"
```

## Uninstall

```bash
./uninstall.sh
```

## Disclaimer & Support

- **Vibe-Coded by a Non-Programmer**: This entire codebase, along with its scripts and configuration templates, was created by a non-programmer through AI-assisted "vibe coding". Expect rough edges, unidiomatic patterns, and untested edge cases. Review the code carefully before running it on your machine.
- **Alpha / Personal Hobby Project**: This tool is an experimental, alpha-stage personal project created out of hobby interest. Features, file layouts, and behavior may change or break without notice, and it is not intended for production environments.
- **No Support / Provided As-Is**: This software is provided "as is", without warranty of any kind, express or implied. The author provides no technical support, maintenance guarantees, or commitment to respond to issues, feature requests, or pull requests. Use at your own risk.
- **Testing & Responsible Use**: Intended solely for local testing, research, and personal experimentation. You are solely responsible for ensuring that your use complies with all applicable laws as well as the Terms of Service, `robots.txt` directives, and rate limits of any websites you access.
- **No Affiliation**: This is an independent project and is not affiliated with, endorsed by, or officially supported by any third-party agent runtime or service.

## License

MIT License — see [`LICENSE`](LICENSE).
