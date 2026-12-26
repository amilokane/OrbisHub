#!/usr/bin/env bash
set -euo pipefail
umask 077

start_ts=$(date +%s)
mode="managed"
hub_url=""
token="${ORBISHUB_NODE_TOKEN:-}"
enroll_code="${ORBISHUB_ENROLL_CODE:-}"
node_id="${ORBISHUB_NODE_ID:-}"
version="latest"
image="${ORBISHUB_AGENT_IMAGE:-}"
gh_proxy="${ORBISHUB_GITHUB_PROXY:-}"
event_token=""
asset_token=""

die() {
  printf 'Error: %s\n' "$*" >&2
  exit 1
}

usage() {
  cat <<'EOF'
Usage:
  install-agent-docker.sh [--plain | --managed] --hub-url URL [--node-id ID] (--enroll-code CODE | --node-token TOKEN) [--version VER] [--image IMAGE] [--github-proxy URL] [--event-token TOK] [--asset-token TOK]
  install-agent-docker.sh <hub_url> [token] [version]
EOF
}

pos=()
while (($#)); do
  case "$1" in
    --help|-h) usage; exit 0 ;;
    --plain) mode="plain"; shift ;;
    --managed) mode="managed"; shift ;;
    --hub-url|--node-id|--enroll-code|--node-token|--version|--image|--github-proxy|--event-token|--asset-token)
      [[ $# -ge 2 && -n $2 && $2 != --* ]] || die "Missing value for $1"
      case "$1" in
        --hub-url) hub_url=$2 ;;
        --node-id) node_id=$2 ;;
        --enroll-code) enroll_code=$2 ;;
        --node-token) token=$2 ;;
        --version) version=$2 ;;
        --image) image=$2 ;;
        --github-proxy) gh_proxy=$2 ;;
        --event-token) event_token=$2 ;;
        --asset-token) asset_token=$2 ;;
      esac
      shift 2 ;;
    *) pos+=("$1"); shift ;;
  esac
done

if [[ -z $hub_url && ${#pos[@]} -ge 1 ]]; then hub_url=${pos[0]}; fi
if [[ -z $token && -z $enroll_code && ${#pos[@]} -ge 2 ]]; then token=${pos[1]}; fi
if [[ $version == latest && ${#pos[@]} -ge 3 ]]; then version=${pos[2]}; fi

event_seq=0
report_event() {
  local stage=$1 res=$2 err_code=${3:-} detail=${4:-}
  [[ -n $hub_url && -n $event_token ]] || return 0
  command -v curl >/dev/null 2>&1 || return 0
  event_seq=$((event_seq + 1))
  local now_s dur_ms escaped_detail
  now_s=$(date +%s)
  dur_ms=$(( (now_s - start_ts) * 1000 ))
  escaped_detail=${detail//\\/\\\\}
  escaped_detail=${escaped_detail//\"/\\\"}
  escaped_detail=${escaped_detail//$'\n'/ }
  curl -fsS --connect-timeout 3 --max-time 5 \
    -H "Authorization: Bearer ${event_token}" \
    -H "Content-Type: application/json" \
    -d "{\"seq\":${event_seq},\"stage\":\"${stage}\",\"result\":\"${res}\",\"error_code\":\"${err_code}\",\"duration_ms\":${dur_ms},\"detail\":\"${escaped_detail}\"}" \
    "${hub_url%/}/api/agent/install-events" >/dev/null 2>&1 || true
}

fail_stage() {
  local stage=$1 code=$2 msg=$3
  report_event "$stage" "failed" "$code" "$msg"
  die "$msg"
}

if [[ $EUID -ne 0 ]]; then
  die 'Run with sudo (root privileges required).'
fi

report_event "preflight" "started"
hub_url_pattern='^https?://(\[[0-9A-Fa-f:]+\]|[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?)(:[0-9]{1,5})?(/[A-Za-z0-9._~%/-]*)?$'
if [[ ! $hub_url =~ $hub_url_pattern ]]; then
  fail_stage "preflight" "invalid_hub_url" 'Hub URL must be a public HTTP(S) base URL without credentials, query, or fragment.'
fi
if [[ -z $token && -z $enroll_code && -r /dev/tty ]]; then
  IFS= read -r -s -p 'Node token or enrollment code from the Hub console: ' secret_input < /dev/tty
  printf '\n' > /dev/tty
  if [[ $secret_input == enroll_* ]]; then
    enroll_code="$secret_input"
  else
    token="$secret_input"
  fi
fi
if [[ -z $enroll_code && ! $token =~ ^[A-Za-z0-9_.-]+$ ]]; then
  fail_stage "preflight" "missing_credential" 'A node token or ORBISHUB_ENROLL_CODE from the Hub console is required.'
fi
if [[ -n $enroll_code && ! $enroll_code =~ ^[A-Za-z0-9_.-]+$ ]]; then
  fail_stage "preflight" "invalid_enroll_code" 'Invalid enrollment code format.'
fi
for tool in docker sha256sum curl; do
  command -v "$tool" >/dev/null || fail_stage "preflight" "missing_tool" "Install $tool before running this installer"
done
docker info >/dev/null 2>&1 || fail_stage "preflight" "docker_not_running" 'Start the Docker daemon before running this installer'
[[ $version == latest || $version =~ ^v[0-9A-Za-z._-]+$ ]] || fail_stage "preflight" "invalid_version" 'Invalid version'
if [[ -z $image ]]; then
  if [[ $version == latest ]]; then
    image="ghcr.io/amilokane/orbishub-agent:latest"
  else
    image="ghcr.io/amilokane/orbishub-agent:$version"
  fi
fi

# Verify Hub reachability before touching containers.
curl -fsSLg --connect-timeout 6 --max-time 12 "${hub_url%/}/healthz" >/dev/null || \
  fail_stage "preflight" "hub_unreachable" "Hub health check failed at ${hub_url%/}/healthz"

if [[ -n $node_id && $node_id =~ ^[0-9]+$ ]]; then
  install_id="node-$node_id"
else
  seed="${token:-$enroll_code}"
  install_id=$(printf '%s' "$seed" | sha256sum | cut -c1-12)
fi
container_name="orbishub-agent-$install_id"
volume_name="${container_name}-data"
project_name="orbishub-agent-$install_id"

wait_container_ready() (
  min_ts=$((start_ts - 2))
  ready_pattern='s/.*"ready_at"[[:space:]]*:[[:space:]]*\([0-9][0-9]*\)[[:space:]]*[,}].*/\1/p'
  attempt=0
  while [ "$attempt" -lt 60 ]; do
    if "$@" sh -c '
      min_ts=$1
      ts=$(sed -n "$2" /agent-data/agent-ready.json) || exit 1
      case "$ts" in *[!0-9]*) exit 1 ;; esac
      [ "${ts:-0}" -ge "$min_ts" ]
    ' sh "$min_ts" "$ready_pattern" >/dev/null 2>&1; then
      return 0
    fi
    attempt=$((attempt + 1))
    sleep 1
  done
  return 1
)

if [[ $mode == "plain" ]]; then
  report_event "preflight" "done"
  # Ownership check on existing container (prevent clobbering another Hub/node).
  had_existing=false
  backup_name="${container_name}-prev"
  if docker inspect "$container_name" >/dev/null 2>&1; then
    existing_hub=$(docker inspect -f '{{ index .Config.Labels "orbishub.hub_url" }}' "$container_name" 2>/dev/null || true)
    if [[ -z $existing_hub ]]; then
      existing_hub=$(docker inspect -f '{{ range .Config.Env }}{{ println . }}{{ end }}' "$container_name" 2>/dev/null | awk -F= '$1=="ORBISHUB_HUB_URL"{print $2; exit}' || true)
    fi
    if [[ -n $existing_hub && "${existing_hub%/}" != "${hub_url%/}" ]]; then
      fail_stage "preflight" "ownership_mismatch" "Existing container $container_name belongs to a different Hub ($existing_hub). Aborting to protect data."
    fi
    existing_vol=$(docker inspect -f '{{ range .Mounts }}{{ if eq .Destination "/agent-data" }}{{ .Name }}{{ end }}{{ end }}' "$container_name" 2>/dev/null || true)
    if [[ -n $existing_vol ]]; then
      volume_name="$existing_vol"
    fi
    had_existing=true
  fi

  report_event "download" "started" "" "pulling $image"
  printf 'Pulling prebuilt Agent image (%s)...\n' "$image"
  docker pull "$image" || fail_stage "download" "image_pull_failed" "Failed to pull Docker image $image"
  report_event "download" "done"

  report_event "start" "started"
  if $had_existing; then
    docker rm -f "$backup_name" >/dev/null 2>&1 || true
    docker stop "$container_name" >/dev/null 2>&1 || true
    docker rename "$container_name" "$backup_name"
  fi

  docker_env=(
    -e "ORBISHUB_HUB_URL=$hub_url"
    -e "ORBISHUB_DATA_DIR=/agent-data"
    -e "ORBISHUB_HOST_NETWORK=1"
  )
  if [[ -n $node_id ]]; then docker_env+=(-e "ORBISHUB_NODE_ID=$node_id"); fi
  if [[ -n $enroll_code ]]; then
    docker_env+=(-e "ORBISHUB_ENROLL_CODE=$enroll_code")
  else
    docker_env+=(-e "ORBISHUB_NODE_TOKEN=$token")
  fi

  if ! docker run -d \
    --name "$container_name" \
    --restart unless-stopped \
    --network host \
    --cap-add NET_RAW \
    --cap-add NET_BIND_SERVICE \
    --label "orbishub.hub_url=${hub_url%/}" \
    --label "orbishub.node_id=${node_id}" \
    --label "orbishub.install_id=${install_id}" \
    "${docker_env[@]}" \
    -v "${volume_name}:/agent-data" \
    "$image" >/dev/null; then
    if $had_existing; then
      docker rm -f "$container_name" >/dev/null 2>&1 || true
      docker rename "$backup_name" "$container_name" >/dev/null 2>&1 || true
      docker start "$container_name" >/dev/null 2>&1 || true
    fi
    fail_stage "start" "container_start_failed" "Failed to start container $container_name"
  fi

  if ! wait_container_ready docker exec "$container_name"; then
    echo "Diagnostic logs: docker logs --tail 80 $container_name" >&2
    docker logs --tail 30 "$container_name" >&2 || true
    if $had_existing; then
      docker rm -f "$container_name" >/dev/null 2>&1 || true
      docker rename "$backup_name" "$container_name" >/dev/null 2>&1 || true
      docker start "$container_name" >/dev/null 2>&1 || true
      echo "Restored previous container $container_name." >&2
    fi
    fail_stage "start" "agent_ready_timeout" "Container $container_name did not confirm readiness with Hub within 60 seconds"
  fi

  if $had_existing; then
    docker rm -f "$backup_name" >/dev/null 2>&1 || true
  fi
  report_event "start" "done" "" "image=$image"
  elapsed=$(( $(date +%s) - start_ts ))
  printf 'OrbisHub Agent (%s) started in container %s and connected in %ds.\n' "$image" "$container_name" "$elapsed"
  printf 'Logs: docker logs --tail 80 %s\n' "$container_name"
  exit 0
fi

# Managed Docker + Host Service mode (Compose v2 + systemd)
docker compose version >/dev/null 2>&1 || fail_stage "preflight" "no_compose" 'Install Docker Compose v2 (or pass --plain for standalone Docker)'
[[ -d /run/systemd/system ]] || fail_stage "preflight" "no_systemd" 'Host port hopping requires systemd. Pass --plain for standalone Docker without systemd.'
report_event "preflight" "done"

install_dir="/opt/orbishub-agent-$install_id"
[[ ! -e $install_dir || -f $install_dir/.env ]] || fail_stage "preflight" "unexpected_install_dir" 'Unexpected existing installation directory'
if [[ -f $install_dir/.env ]]; then
  existing_hub=$(awk -F= '$1=="ORBISHUB_HUB_URL"{print $2; exit}' "$install_dir/.env" || true)
  if [[ -n $existing_hub && "${existing_hub%/}" != "${hub_url%/}" ]]; then
    fail_stage "preflight" "ownership_mismatch" "Existing installation in $install_dir belongs to a different Hub ($existing_hub)."
  fi
fi

installer=$(mktemp)
env_backup=""
compose_backup=""
prev_image_ref=""
cleanup_managed() {
  local rc=$?
  trap - EXIT
  set +e
  rm -f -- "$installer"
  if ((rc != 0)) && [[ -n $env_backup && -f $env_backup ]]; then
    cp -a "$env_backup" "$install_dir/.env"
    if [[ -n $prev_image_ref ]]; then
      if grep -q '^ORBISHUB_AGENT_IMAGE=' "$install_dir/.env" 2>/dev/null; then
        sed -i "s|^ORBISHUB_AGENT_IMAGE=.*|ORBISHUB_AGENT_IMAGE=$prev_image_ref|" "$install_dir/.env"
      else
        printf 'ORBISHUB_AGENT_IMAGE=%s\n' "$prev_image_ref" >> "$install_dir/.env"
      fi
    fi
    if [[ -n $compose_backup && -f $compose_backup ]]; then
      cp -a "$compose_backup" "$install_dir/deploy/docker-compose.agent.yml"
    fi
    if docker compose --project-name "$project_name" --env-file "$install_dir/.env" \
      -f "$install_dir/deploy/docker-compose.agent.yml" up -d >/dev/null 2>&1; then
      echo "Restored previous Compose configuration in $install_dir." >&2
    else
      echo "WARNING: Failed to restore previous Compose configuration in $install_dir." >&2
    fi
  fi
  [[ -z $env_backup ]] || rm -f -- "$env_backup"
  [[ -z $compose_backup ]] || rm -f -- "$compose_backup"
  exit "$rc"
}
trap cleanup_managed EXIT

report_event "download" "started" "" "installing host helper and pulling $image"
curl -fsSLg "${hub_url%/}/install/agent.sh" -o "$installer"
host_args=(--host-only --version "$version")
if [[ -n $gh_proxy ]]; then host_args+=(--github-proxy "$gh_proxy"); fi
if [[ -n $hub_url ]]; then host_args+=(--hub-url "$hub_url"); fi
if [[ -n $asset_token ]]; then host_args+=(--asset-token "$asset_token"); fi
bash "$installer" "${host_args[@]}" || fail_stage "download" "host_helper_failed" 'Host service unavailable. Check orbishub-host.service before retrying.'
access_gid=$(stat -c %g /run/orbishub-host/control.sock)
[[ $access_gid =~ ^[1-9][0-9]*$ ]] || fail_stage "preflight" "missing_host_gid" 'Missing host socket group. Check orbishub-host.service.'

install -d -m 0750 "$install_dir/deploy"
if [[ -f $install_dir/.env ]]; then
  env_backup=$(mktemp)
  cp -a "$install_dir/.env" "$env_backup"
fi
if [[ -f $install_dir/deploy/docker-compose.agent.yml ]]; then
  compose_backup=$(mktemp)
  cp -a "$install_dir/deploy/docker-compose.agent.yml" "$compose_backup"
  prev_cid=$(docker compose --project-name "$project_name" --env-file "$install_dir/.env" \
    -f "$install_dir/deploy/docker-compose.agent.yml" ps -q agent 2>/dev/null | head -n1 || true)
  if [[ -n $prev_cid ]]; then
    prev_img_id=$(docker inspect -f '{{.Image}}' "$prev_cid" 2>/dev/null || true)
    if [[ -n $prev_img_id ]]; then
      prev_image_ref=$(docker inspect -f '{{if .RepoDigests}}{{index .RepoDigests 0}}{{end}}' "$prev_img_id" 2>/dev/null || true)
      if [[ -z $prev_image_ref ]]; then
        prev_image_ref="$prev_img_id"
      fi
    fi
  fi
fi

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
  -f "$install_dir/deploy/docker-compose.agent.yml" pull || fail_stage "download" "image_pull_failed" "Failed to pull $image"
report_event "download" "done"

report_event "start" "started"
docker compose --project-name "$project_name" --env-file "$install_dir/.env" \
  -f "$install_dir/deploy/docker-compose.agent.yml" up -d || fail_stage "start" "compose_up_failed" "docker compose up failed"

for attempt in {1..15}; do
  if docker compose --project-name "$project_name" --env-file "$install_dir/.env" \
    -f "$install_dir/deploy/docker-compose.agent.yml" exec -T agent \
    setpriv --reuid=orbishub --regid=orbishub --init-groups -- sh -c 'test -S /run/orbishub-host/control.sock && test -w /run/orbishub-host/control.sock'; then
    break
  fi
  if ((attempt == 15)); then
    fail_stage "start" "host_socket_unwritable" 'Agent cannot access the host service socket. Check group permissions and mount, then retry.'
  fi
  sleep 1
done

if ! wait_container_ready docker compose --project-name "$project_name" --env-file "$install_dir/.env" \
  -f "$install_dir/deploy/docker-compose.agent.yml" exec -T agent; then
  printf 'Diagnostic logs: docker compose --project-name %s logs --tail 80 agent\n' "$project_name" >&2
  fail_stage "start" "agent_ready_timeout" "Agent container did not confirm readiness with Hub within 60 seconds"
fi

# Disarm rollback on success
rm -f -- "$env_backup" "$compose_backup"
env_backup=""
compose_backup=""
report_event "start" "done" "" "image=$image"
elapsed=$(( $(date +%s) - start_ts ))
printf 'OrbisHub Agent (%s) started in %s and connected in %ds.\n' "$image" "$install_dir" "$elapsed"
printf 'Logs: docker compose --project-name %s logs --tail 80 agent\n' "$project_name"
