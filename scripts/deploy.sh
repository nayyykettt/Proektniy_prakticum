#!/usr/bin/env bash
# Run in a dedicated, private staging directory. SSH can supply only a digest.
set -euo pipefail
umask 077
mkdir .deploy-lock
trap 'rmdir .deploy-lock' EXIT
current=
previous=
if [[ -e state ]]; then
  read -r current previous < state
  [[ $current =~ ^[a-f0-9]{64}$ ]]
  docker inspect "$current" >/dev/null
fi

ready() {
  for ((i=0; i<45; i++)); do
    [[ $(docker inspect -f '{{.State.Running}}' "$1") == true ]] || return 1
    if docker exec "$1" /teampulse healthcheck >/dev/null 2>&1; then return 0; fi
    sleep 1
  done
  echo "Readiness timeout" >&2
  return 1
}

case ${1:-deploy} in
  deploy)
    read -r digest
    [[ $digest =~ ^sha256:[0-9a-f]{64}$ ]]
    image="$(cat registry)@$digest"
    if [[ -n $current ]]; then
      current_image=$(docker inspect -f '{{.Config.Image}}' "$current")
      if [[ $current_image == "$image" ]]; then
        if ! ready "$current"; then
          echo "Current digest is not ready; inspect it or roll back." >&2
          exit 1
        fi
        echo "Already ready: $current"
        exit 0
      fi
    fi
    docker pull "$image"
    ;;
  rollback)
    [[ $previous =~ ^[a-f0-9]{64}$ ]]
    docker inspect "$previous" >/dev/null
    ;;
  smoke) image=${2:?local test image} ;;
  *) exit 2 ;;
esac

if [[ ${1:-} == rollback ]]; then
  next=$previous
else
  next=$(docker create --env-file .env --stop-timeout 30 \
    -p "127.0.0.1:${STAGING_PORT:-18080}:8080" --label "teampulse.stage=$PWD" "$image")
fi

recover() {
  trap - EXIT
  echo "Deployment failed, candidate $next" >&2
  docker stop "$next" >/dev/null
  if [[ -n $current ]]; then
    docker start "$current"
    ready "$current"
  fi
  rmdir .deploy-lock
  exit 1
}
trap recover EXIT
if [[ -n $current ]]; then
  docker stop "$current"
  if [[ ${1:-} != rollback ]]; then
    # Independent anonymous volume, including the SQLite WAL and generated key.
    docker cp -a "$current:/data/." - | docker cp -a - "$next:/data/"
  fi
fi
docker start "$next"
ready "$next"
docker update --restart unless-stopped "$next" >/dev/null
echo "$next $current" > state.new
mv state.new state
trap 'rmdir .deploy-lock' EXIT
echo "Ready: $next"
