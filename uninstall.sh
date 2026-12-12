#!/usr/bin/env bash
set -euo pipefail

INSTALL_DIR="${LLM_SEARCH_HARNESS_HOME:-$HOME/.local/share/llm-search-harness}"
SYSTEMD_DIR="$HOME/.config/systemd/user"
SKILLS_DIR="${AGENT_SKILLS_DIR:-$HOME/.agents/skills/llm-search-harness}"

if command -v systemctl >/dev/null 2>&1; then
  systemctl --user disable --now llm-search-harness-scraper.service llm-search-harness-sync.service 2>/dev/null || true
  rm -f "$SYSTEMD_DIR/llm-search-harness-scraper.service" "$SYSTEMD_DIR/llm-search-harness-sync.service"
  systemctl --user daemon-reload
fi

rm -rf "$INSTALL_DIR"
rm -rf "$SKILLS_DIR"

echo "Uninstalled llm-search-harness."
echo "Note: AGENTS.md in your agent workspace (if copied) was not removed automatically."
