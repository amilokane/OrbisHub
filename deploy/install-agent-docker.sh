#!/usr/bin/env bash
set -euo pipefail
umask 077

hub_url="${1:-}"
token="${2:-${ORBISHUB_NODE_TOKEN:-}}"
enroll_code="${ORBISHUB_ENROLL_CODE:-}"
node_id="${ORBISHUB_NODE_ID:-}"
version="${3:-latest}"
image="${ORBISHUB_AGENT_IMAGE:-ghcr.io/amilokane/orbishub-agent:latest}"

die() {
  printf 'Error: %s\n' "$*" >&2
  exit 1
}

if [[ $EUID -ne 0 ]]; then
  die 'Run with sudo, for example: curl -fsSL https://raw.githubusercontent.com/amilokane/OrbisHub/main/deploy/install-agent-docker.sh | sudo bash -s -- https://hub.example.com'
fi
hub_url_pattern='^https?://(\[[0-9A-Fa-f:]+\]|[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?)(:[0-9]{1,5})?(/[A-Za-z0-9._~%/-]*)?$'
if [[ ! $hub_url =~ $hub_url_pattern ]]; then
  die 'Hub URL must be a public HTTP(S) base URL without credentials, query, or fragment.'
fi
if [[ -z $token && -z $enroll_code && -r /dev/tty ]]; then
  IFS= read -r -s -p 'Node token or enrollment code from the Hub console: ' token < /dev/tty
  printf '\n' > /dev/tty
fi
if [[ -z $enroll_code && ! $token =~ ^[A-Za-z0-9_.-]+$ ]]; then
  die 'A node token or ORBISHUB_ENROLL_CODE from the Hub console is required.'
fi
if [[ -n $enroll_code && ! $enroll_code =~ ^[A-Za-z0-9_.-]+$ ]]; then
  die 'Invalid ORBISHUB_ENROLL_CODE format.'
fi
for tool in docker sha256sum curl; do
  command -v "$tool" >/dev/null || die "Install $tool before running this installer"
done
docker compose version >/dev/null 2>&1 || die 'Install Docker Compose v2'
docker info >/dev/null 2>&1 || die 'Start the Docker daemon before running this installer'

if [[ -n $node_id && $node_id =~ ^[0-9]+$ ]]; then
  install_id="node-$node_id"
else
  seed="${token:-$enroll_code}"
  install_id=$(printf '%s' "$seed" | sha256sum | cut -c1-12)
fi
install_dir="/opt/orbishub-agent-$install_id"
project_name="orbishub-agent-$install_id"
[[ ! -e $install_dir || -f $install_dir/.env ]] || die 'Unexpected existing installation directory'
[[ $version == latest || $version =~ ^v[0-9]+[.][0-9]+[.][0-9]+$ ]] || die 'Invalid version'
if [[ $version != latest && -z ${ORBISHUB_AGENT_IMAGE:-} ]]; then image="ghcr.io/amilokane/orbishub-agent:$version"; fi
[[ -d /run/systemd/system ]] || die 'Host port hopping requires systemd. Use plain Docker for standalone deployment.'
installer=$(mktemp)
trap 'rm -f -- "$installer"' EXIT
curl -fsSLg "${hub_url%/}/install/agent.sh" -o "$installer"
bash "$installer" --host-only --version "$version" || die 'Host service unavailable. Check the service before retrying.'
access_gid=$(stat -c %g /run/orbishub-host/control.sock)
[[ $access_gid =~ ^[1-9][0-9]*$ ]] || die 'Missing host socket group. Check orbishub-host.service.'

install -d -m 0750 "$install_dir/deploy"
cat > "$install_dir/.env" <<EOF
ORBISHUB_PROJECT_NAME=$project_name
ORBISHUB_HUB_URL=$hub_url
ORBISHUB_NODE_TOKEN=$token
ORBISHUB_ENROLL_CODE=$enroll_code
ORBISHUB_NODE_ID=$node_id
ORBISHUB_AGENT_IMAGE=$image
ORBISHUB_HOST_GID=$access_gid
EOF
chmod 0600 "$install_dir/.env"

cat > "$install_dir/deploy/docker-compose.agent.yml" <<'EOF'
name: ${ORBISHUB_PROJECT_NAME:-orbishub-agent}
services:
  agent:
    image: ${ORBISHUB_AGENT_IMAGE:-ghcr.io/amilokane/orbishub-agent:latest}
    restart: unless-stopped
    network_mode: host
    cap_add:
      - NET_RAW
      - NET_BIND_SERVICE
    environment:
      ORBISHUB_HUB_URL: ${ORBISHUB_HUB_URL:?set public Hub URL}
      ORBISHUB_NODE_TOKEN: ${ORBISHUB_NODE_TOKEN:-}
      ORBISHUB_ENROLL_CODE: ${ORBISHUB_ENROLL_CODE:-}
      ORBISHUB_DATA_DIR: /agent-data
      ORBISHUB_HOST_NETWORK: "1"
      ORBISHUB_HOST_GID: ${ORBISHUB_HOST_GID:-}
    volumes:
      - agent-data:/agent-data
      - /run/orbishub-host:/run/orbishub-host:ro
volumes:
  agent-data:
EOF

printf 'Pulling prebuilt Agent image (%s)...\n' "$image"
docker compose --project-name "$project_name" --env-file "$install_dir/.env" \
  -f "$install_dir/deploy/docker-compose.agent.yml" pull
docker compose --project-name "$project_name" --env-file "$install_dir/.env" \
  -f "$install_dir/deploy/docker-compose.agent.yml" up -d

for attempt in {1..10}; do
  if docker compose --project-name "$project_name" --env-file "$install_dir/.env" \
    -f "$install_dir/deploy/docker-compose.agent.yml" exec -T agent \
    setpriv --reuid=orbishub --regid=orbishub --init-groups -- sh -c 'test -S /run/orbishub-host/control.sock && test -w /run/orbishub-host/control.sock'; then
    break
  fi
  if ((attempt == 10)); then die 'Agent cannot access the host service socket. Check the group and mount, then retry.'; fi
  sleep 1
done
printf 'Agent started in %s. Confirm that the node is online in the Hub.\n' "$install_dir"
