#!/usr/bin/env bash
set -euo pipefail

REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
INSTALL_DIR="${LLM_SEARCH_HARNESS_HOME:-$HOME/.local/share/llm-search-harness}"
SYSTEMD_DIR="$HOME/.config/systemd/user"
SKILLS_DIR="${AGENT_SKILLS_DIR:-$HOME/.agents/skills/llm-search-harness}"

echo "==> Checking dependencies..."

NODE_BIN="${NODE_BIN:-$(command -v node || true)}"
if [[ -z "$NODE_BIN" && -x "$HOME/.local/node/bin/node" ]]; then
  NODE_BIN="$HOME/.local/node/bin/node"
fi
if [[ -z "$NODE_BIN" ]]; then
  echo "ERROR: node (>=20) not found in PATH. Set NODE_BIN=/path/to/node and retry." >&2
  exit 1
fi

NPM_BIN="${NPM_BIN:-$(command -v npm || true)}"
if [[ -z "$NPM_BIN" && -x "$(dirname "$NODE_BIN")/npm" ]]; then
  NPM_BIN="$(dirname "$NODE_BIN")/npm"
fi
if [[ -z "$NPM_BIN" ]]; then
  echo "ERROR: npm not found. Please install npm alongside node." >&2
  exit 1
fi

GO_BIN="${GO_BIN:-$(command -v go || true)}"
if [[ -z "$GO_BIN" ]]; then
  echo "ERROR: go not found in PATH. Install Go (>=1.21) or set GO_BIN=/path/to/go." >&2
  exit 1
fi

CHROME_BIN="${PLAYWRIGHT_CHROME_EXECUTABLE:-}"
if [[ -z "$CHROME_BIN" ]]; then
  for cand in \
    "$(command -v google-chrome || true)" \
    "$(command -v google-chrome-stable || true)" \
    "$(command -v chromium || true)" \
    "$(command -v chromium-browser || true)" \
    "$HOME/.local/google-chrome/opt/google/chrome/chrome"; do
    if [[ -n "$cand" && -x "$cand" ]]; then
      CHROME_BIN="$cand"
      break
    fi
  done
fi

echo "  node:   $NODE_BIN"
echo "  go:     $GO_BIN"
echo "  chrome: ${CHROME_BIN:-<not found; will fall back to PLAYWRIGHT_BROWSER_CHANNEL=chromium>}"

echo "==> Building Go binary..."
mkdir -p "$REPO_DIR/skill/scripts/bin"
(cd "$REPO_DIR/skill/scripts" && "$GO_BIN" build -o bin/llm_search_harness llm_search_harness.go)

echo "==> Installing runtime files to $INSTALL_DIR..."
mkdir -p "$INSTALL_DIR/skill-src"
cp "$REPO_DIR/server/scrape-server.mjs" "$INSTALL_DIR/scrape-server.mjs"
cp "$REPO_DIR/systemd/sync-skill.sh" "$INSTALL_DIR/sync-skill.sh"
chmod +x "$INSTALL_DIR/sync-skill.sh"
cp "$REPO_DIR/package.json" "$INSTALL_DIR/package.json"
rsync -a --delete "$REPO_DIR/skill/" "$INSTALL_DIR/skill-src/"

echo "==> Installing playwright-core..."
(cd "$INSTALL_DIR" && "$NPM_BIN" install --omit=dev --no-audit --no-fund)

ENV_FILE="$INSTALL_DIR/services.env"
if [[ ! -f "$ENV_FILE" ]]; then
  echo "==> Creating $ENV_FILE..."
  cat > "$ENV_FILE" <<EOF
PLAYWRIGHT_CORE_PATH=$INSTALL_DIR/node_modules/playwright-core/index.mjs
PLAYWRIGHT_CHROME_EXECUTABLE=$CHROME_BIN
PLAYWRIGHT_BROWSER_CHANNEL=chromium
AGENT_SKILLS_DIR=$SKILLS_DIR
PORT=3001
SCRAPE_LOCALE=en-US
SCRAPE_NETWORKIDLE_MS=8000
EOF
else
  echo "==> Keeping existing $ENV_FILE"
fi

echo "==> Installing systemd user units to $SYSTEMD_DIR..."
mkdir -p "$SYSTEMD_DIR"
cp "$REPO_DIR/systemd/llm-search-harness-sync.service" "$SYSTEMD_DIR/llm-search-harness-sync.service"
sed "s|@NODE_BIN@|$NODE_BIN|g" \
  "$REPO_DIR/systemd/llm-search-harness-scraper.service.in" \
  > "$SYSTEMD_DIR/llm-search-harness-scraper.service"

if command -v systemctl >/dev/null 2>&1; then
  systemctl --user daemon-reload
  systemctl --user enable --now llm-search-harness-sync.service llm-search-harness-scraper.service
  echo "==> Waiting for scraper health check..."
  sleep 1
  if curl -fsS http://127.0.0.1:3001/ >/dev/null 2>&1; then
    echo "  OK: scraper listening on http://127.0.0.1:3001/"
  else
    echo "  WARN: scraper did not respond yet. Check: systemctl --user status llm-search-harness-scraper.service"
  fi
else
  echo "WARN: systemctl not found; skipped enabling systemd user units."
fi

echo ""
echo "Done! Skill synced to: $SKILLS_DIR"
echo "Optional: copy templates/AGENTS.md to your agent workspace root to prioritize llm-search-harness."
