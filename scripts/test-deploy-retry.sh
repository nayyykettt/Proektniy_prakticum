#!/usr/bin/env bash
# Exercise a retried digest without a registry, SSH or a Docker daemon.
set -euo pipefail
deploy="$(cd "$(dirname "$0")" && pwd)/deploy.sh"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"

current=$(printf '%064d' 1)
previous=$(printf '%064d' 2)
digest="sha256:$(printf '%064d' 3)"
printf '%s %s\n' "$current" "$previous" > state
cp state expected
echo registry.example/teampulse > registry
export ACTIVE="$current" IMAGE="registry.example/teampulse@$digest"
mkdir bin
cat > bin/docker <<'DOCKER'
#!/usr/bin/env bash
set -eu
case "$*" in
  "inspect $ACTIVE") ;;
  "inspect -f {{.Config.Image}} $ACTIVE") echo "$IMAGE" ;;
  "inspect -f {{.State.Running}} $ACTIVE") echo "$RUNNING" ;;
  "exec $ACTIVE /teampulse healthcheck") [[ $RUNNING == true ]] ;;
  *) echo "$*" >> unexpected; exit 71 ;;
esac
DOCKER
chmod +x bin/docker
export PATH="$PWD/bin:$PATH"

export RUNNING=true
printf '%s\n' "$digest" | "$deploy"
cmp state expected
test ! -e unexpected
test ! -e .deploy-lock

# A stopped current release must not be reported ready, nor replace rollback state.
export RUNNING=false
if printf '%s\n' "$digest" | "$deploy"; then
  echo 'Stopped deployment was reported ready' >&2
  exit 1
fi
cmp state expected
test ! -e unexpected
test ! -e .deploy-lock
echo 'PASS: repeated deploy preserves current and previous containers'
