#!/usr/bin/env bash
set -euo pipefail
umask 077

hub_url="${1:-}"
token="${ORBISHUB_NODE_TOKEN:-}"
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
if [[ -z $token && -r /dev/tty ]]; then
  IFS= read -r -s -p 'Node token from the Hub console: ' token < /dev/tty
  printf '\n' > /dev/tty
fi
if [[ ! $token =~ ^[A-Za-z0-9_.-]+$ ]]; then
  die 'A node token from the Hub console is required. Pass ORBISHUB_NODE_TOKEN or run from an interactive terminal.'
fi
for tool in docker sha256sum; do
  command -v "$tool" >/dev/null || die "Install $tool before running this installer"
done
docker compose version >/dev/null 2>&1 || die 'Install Docker Compose v2'
docker info >/dev/null 2>&1 || die 'Start the Docker daemon before running this installer'

install_id=$(printf '%s' "$token" | sha256sum | cut -c1-12)
install_dir="/opt/orbishub-agent-$install_id"
project_name="orbishub-agent-$install_id"
[[ ! -e $install_dir ]] || die "$install_dir already exists. Remove the old installation or choose another node token."

install -d -m 0750 "$install_dir/deploy"
cat > "$install_dir/.env" <<EOF
ORBISHUB_PROJECT_NAME=$project_name
ORBISHUB_HUB_URL=$hub_url
ORBISHUB_NODE_TOKEN=$token
ORBISHUB_AGENT_IMAGE=$image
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
      ORBISHUB_NODE_TOKEN: ${ORBISHUB_NODE_TOKEN:?set node token}
      ORBISHUB_DATA_DIR: /agent-data
    volumes:
      - agent-data:/agent-data
volumes:
  agent-data:
EOF

printf 'Pulling prebuilt Agent image (%s)...\n' "$image"
docker compose --project-name "$project_name" --env-file "$install_dir/.env" \
  -f "$install_dir/deploy/docker-compose.agent.yml" pull
docker compose --project-name "$project_name" --env-file "$install_dir/.env" \
  -f "$install_dir/deploy/docker-compose.agent.yml" up -d

printf 'Agent started in %s. Confirm that the node is online in the Hub.\n' "$install_dir"
