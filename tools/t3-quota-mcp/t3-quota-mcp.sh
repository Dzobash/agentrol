#!/usr/bin/env bash
# Script-style launcher: run the Go sources directly, no build step needed.
#
#   ./t3-quota-mcp.sh                      # CLI, all providers
#   ./t3-quota-mcp.sh --recommend --compact
#   ./t3-quota-mcp.sh --mcp                # MCP stdio server
#
# If a compiled ./bin/t3-quota-mcp exists and is newer than every .go file,
# it is used instead (instant start). Otherwise `go run` compiles into Go's
# build cache (first run ~30-60s for the SQLite driver; later runs ~0.3s).
set -euo pipefail

DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
BIN="$DIR/bin/t3-quota-mcp"

if [[ -x "$BIN" ]] && [[ -z "$(find "$DIR" -maxdepth 1 \( -name '*.go' -o -name 'routes.json' -o -name 'go.mod' -o -name 'go.sum' \) -newer "$BIN" -print -quit)" ]]; then
  exec "$BIN" "$@"
fi

if ! command -v go >/dev/null 2>&1; then
  echo "t3-quota-mcp: Go toolchain not found (need Go >= 1.26). See README.md." >&2
  exit 127
fi

# -C keeps the module root as the build dir without changing the program's cwd.
exec go -C "$DIR" run . "$@"
