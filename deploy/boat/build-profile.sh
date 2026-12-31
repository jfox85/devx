#!/bin/bash
# Run from a DevX checkout after building web/dist. No auth files or sessions.
set -euo pipefail
umask 077
source_dir=${1:?path to pi-config}
dest=${2:?output directory}
mkdir -p "$dest"
work=$(mktemp -d)
trap 'rm -r "$work"' EXIT
mkdir -p "$work/bin" "$work/pi/extensions/shared" "$work/pi/prompts"
export GOOS=linux GOARCH=amd64 CGO_ENABLED=0 COPYFILE_DISABLE=1
go build -p 2 -o "$work/bin/devx" .
go build -p 2 -o "$work/bin/devx-access" ./cmd/devx-access
cp "$source_dir"/prompts/*.md "$work/pi/prompts/"
cp "$source_dir"/extensions/{devx-agent-watch,devx-session-flag}.ts "$work/pi/extensions/"
cp "$source_dir"/extensions/shared/devx-session-state.ts "$work/pi/extensions/shared/"
python3 - "$source_dir/models.host.json" "$dest/models.json" <<'PY'
import json,sys
models=json.load(open(sys.argv[1]))['providers']['anthropic-cli']['models']
allowed={'claude-opus-5-6','claude-sonnet-5-6','claude-opus-5-5'}
selected=[{k:m[k] for k in ('id','name','reasoning','input','contextWindow','maxTokens')} for m in models if m['id'] in allowed]
assert {m['id'] for m in selected}==allowed
json.dump(selected,open(sys.argv[2],'w'))
PY
tar czf "$dest/base.tar.gz" -C "$work" .
