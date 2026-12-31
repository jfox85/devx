#!/bin/bash
set -euo pipefail
umask 077
cd "$HOME/.devx-worker"
tar xzf base.tar.gz
chmod 700 bin/* layout
export PATH="$PWD/bin:$PATH"
if ! (command -v tmuxp && command -v ttyd) >/dev/null; then
 sudo apt-get update -qq
 sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq tmuxp ttyd
fi
mkdir -p ~/.config/devx ~/.pi/agent
cp -R pi/. ~/.pi/agent/
cp models.json settings.json ~/.pi/agent/
cp config.yaml ~/.config/devx/
if [ ! -e ~/.config/devx/sessions.json ]; then
 printf '%s\n' '{"sessions":{}}' > ~/.config/devx/sessions.json
fi
cat > bin/git-credential-devx <<'PY'
#!/usr/bin/python3
import pathlib,json,sys,urllib.request
if sys.argv[1]!='get':sys.exit(0)
d=json.loads((pathlib.Path.home()/'.devx-worker/repo.json').read_text())
args=dict(l.strip().split('=',1) for l in sys.stdin if '=' in l)
if args and (args.get('host')!='github.com' or args.get('protocol')!='https' or args.get('path') not in (d['repo'],d['repo']+'.git')):sys.exit(0)
req=urllib.request.Request('http://127.0.0.1:17980/github',data=b'',headers={'Authorization':'Bearer '+d['key']})
token=json.load(urllib.request.urlopen(req,timeout=18))['token']
print('username=x-access-token\npassword='+token)
PY
chmod 700 bin/git-credential-devx
git config --global credential.https://github.com.useHttpPath true
git config --global credential.https://github.com.helper ''
git config --global --add credential.https://github.com.helper "$PWD/bin/git-credential-devx"
git config --global user.name 'DevX Boat'
git config --global user.email 'devx-boat@users.noreply.github.com'
cat >bin/gh <<'SH'
#!/bin/bash
set -eo pipefail
GH_TOKEN=$("$HOME/.devx-worker/bin/git-credential-devx" get </dev/null | sed -n 's/^password=//p')
export GH_TOKEN
exec /usr/bin/gh "$@"
SH
chmod 700 bin/gh
repo=$(python3 -c 'import json;print(json.load(open("repo.json"))["repo"])')
alias=$(python3 -c 'import json;print(json.load(open("repo.json"))["alias"])')
export GIT_TERMINAL_PROMPT=0
git clone --quiet "https://github.com/$repo.git" "$HOME/project"
cd "$HOME/project"
branch=$(git branch --show-current)
devx project add . --alias "$alias" --default-branch "$branch" --auto-pull=false
cd "$HOME/.devx-worker"
echo 'export PATH="$HOME/.devx-worker/bin:$PATH"' >> ~/.bashrc
tmux new-session -d -s devx-runtime "exec devx web --worker-config $PWD/report.json >report.log 2>&1"
tmux new-window -d -t devx-runtime "exec devx-access -config $PWD/access.json -reporter $PWD/report.json >access.log 2>&1"
