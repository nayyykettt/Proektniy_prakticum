#!/usr/bin/env bash
set -euo pipefail
deploy="$(cd "$(dirname "$0")" && pwd)/deploy.sh"
work=$(mktemp -d)
cd "$work"
cleanup() {
  docker ps -aq --filter "label=teampulse.stage=$PWD" | while read -r id; do
    docker rm -fv "$id" >/dev/null
  done
  rm -f .env state state.new first.key second.key
  rmdir "$work"
}
trap cleanup EXIT
export STAGING_PORT=0
# The smoke fixture is accessible only on a random loopback port.
token=$(openssl rand -hex 24)
printf 'API_TOKEN=%s\nALLOW_LOCAL_REPOS=true\nSYNC_INTERVAL=0s\n' "$token" > .env
projects() {
  local addr
  addr=$(docker port "$1" 8080/tcp)
  shift
  curl -fsS --max-time 5 -H "Authorization: Bearer $token" -H 'Content-Type: application/json' \
    "http://$addr/api/projects" "$@"
}
create_project() {
  projects "$1" --data "{\"name\":\"$2\",\"repo_url\":\"/data/repos\"}" >/dev/null
}
"$deploy" smoke "$1"
read -r first _ < state
create_project "$first" before-update
"$deploy" smoke "$1"
read -r second _ < state
[[ "$first" != "$second" ]]
docker cp "$first:/data/secret.key" first.key
docker cp "$second:/data/secret.key" second.key
test -s first.key
cmp first.key second.key
projects "$second" | grep -q before-update
create_project "$second" after-update
projects "$second" | grep -q after-update
"$deploy" rollback
read -r active _ < state
[[ "$active" == "$first" ]]
restored=$(projects "$first")
[[ "$restored" == *before-update* && "$restored" != *after-update* ]]
echo 'MAX_COMMITS=0' > .env
if "$deploy" smoke "$1"; then echo "Invalid deployment accepted" >&2; exit 1; fi
read -r active _ < state
[[ "$active" == "$first" ]]
docker exec "$first" /teampulse healthcheck
projects "$first" | grep -q before-update
