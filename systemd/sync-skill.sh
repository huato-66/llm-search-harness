#!/usr/bin/env bash
# llm-search-harness: Syncs the target agent skill directory with the canonical skill-src.
# Idempotent. Invoked on login by llm-search-harness-sync.service so agent runtimes pick up
# updates automatically on startup.
set -euo pipefail
SRC="${LLM_SEARCH_HARNESS_HOME:-$HOME/.local/share/llm-search-harness}/skill-src"
DST="${AGENT_SKILLS_DIR:-$HOME/.agents/skills/llm-search-harness}"
mkdir -p "$DST"
rsync -a --delete "$SRC/" "$DST/"
