#!/bin/bash
# Run from Core with a sibling plugin-livetv checkout containing CORE-4968.
set -euo pipefail
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
git -C "${PLUGIN_REPO:-../beamfall-plugin-livetv}" archive 104120a6c44b928d2b59e93e2317deeb1d53f10c | tar -x -C "$work"
mkdir "$work/preview"
cp script/virtual-preview/main_js.go "$work/preview/main.go"
(cd "$work" && GOWORK=off GOOS=js GOARCH=wasm go build -trimpath -ldflags="-s -w" -o channels.wasm ./preview)
out=internal/web/app/.vite/virtual
mkdir -p "$out"
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" "$out/runtime.js"
cp "$work/channels.wasm" "$out/channels.wasm"
