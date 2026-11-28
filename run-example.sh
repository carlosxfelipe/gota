#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"

PORT=3000

find_listening_pids() {
  if command -v lsof >/dev/null 2>&1; then
    lsof -tiTCP:"$PORT" -sTCP:LISTEN 2>/dev/null || true
  elif command -v fuser >/dev/null 2>&1; then
    fuser -n tcp "$PORT" 2>/dev/null | tr -s ' ' '\n' | grep -E '^[0-9]+$' || true
  elif command -v ss >/dev/null 2>&1; then
    ss -lptn "sport = :$PORT" 2>/dev/null | grep -oE 'pid=[0-9]+' | cut -d= -f2 | sort -u || true
  else
    echo "⚠️  Neither lsof, fuser, nor ss found; skipping port check." >&2
  fi
}

free_port() {
  local pids
  pids="$(find_listening_pids)"
  if [[ -z "$pids" ]]; then
    return 0
  fi

  echo "🔌 Port $PORT is in use (PID(s): $(echo "$pids" | tr '\n' ' ')). Stopping..."
  for pid in $pids; do
    kill -TERM "$pid" 2>/dev/null || true
  done

  for _ in {1..30}; do
    pids="$(find_listening_pids)"
    if [[ -z "$pids" ]]; then
      echo "✅ Port $PORT is now free."
      return 0
    fi
    sleep 0.1
  done

  echo "⚡ Force-killing remaining process(es) on port $PORT..."
  for pid in $pids; do
    if ! kill -KILL "$pid" 2>/dev/null; then
      echo "❌ Failed to stop PID $pid on port $PORT (check permissions)." >&2
      exit 1
    fi
  done

  sleep 0.2
  if [[ -n "$(find_listening_pids)" ]]; then
    echo "❌ Port $PORT is still occupied." >&2
    exit 1
  fi
  echo "✅ Port $PORT is now free."
}

free_port
echo "💧 Starting Gota example on :$PORT..."
exec go run ./examples/main.go "$@"
