#!/usr/bin/env bash
set -euo pipefail
umask 077

repo="amilokane/OrbisHub"
image="${ORBISHUB_IMAGE:-ghcr.io/amilokane/orbishub:latest}"
install_dir="${ORBISHUB_INSTALL_DIR:-/opt/orbishub}"
mode="${ORBISHUB_MODE:-auto}"
https_port="${ORBISHUB_HTTPS_PORT:-443}"
version="${ORBISHUB_VERSION:-latest}"
requested_version="${ORBISHUB_VERSION:-}"
gh_proxy="${ORBISHUB_GITHUB_PROXY:-}"
action="install"
domain=""

die() {
  printf 'Error: %s\n' "$*" >&2
  exit 1
}

usage() {
  cat <<'EOF'
Usage:
  install.sh [OPTIONS] <domain>
  install.sh --upgrade [--mode systemd|docker] [--version VER] [--github-proxy URL]
  install.sh --uninstall [--mode systemd|docker]

Options:
  --mode systemd|docker   Deployment mode (default: auto; uses docker if available, otherwise zero-Docker systemd)
  --https-port PORT       Public HTTPS port for Caddy (default: 443; e.g. 8443 to leave 443 free for a local proxy node)
  --version VER           Release tag like v1.0.8 or "latest" (default: latest)
  --github-proxy URL      Optional HTTPS mirror prefix for GitHub Release downloads
  --install-dir DIR       Docker install directory (default: /opt/orbishub)
  --upgrade               Upgrade an existing installation in place (preserves data)
  --uninstall             Stop and remove services (preserves data)
  -h, --help              Show this help
EOF
}

while (($#)); do
  case "$1" in
    -h|--help) usage; exit 0 ;;
    --upgrade) action="upgrade"; shift ;;
    --uninstall) action="uninstall"; shift ;;
    --mode|--https-port|--version|--github-proxy|--install-dir)
      [[ $# -ge 2 && -n $2 && $2 != --* ]] || die "Missing value for $1"
      case "$1" in
        --mode) mode=$2 ;;
        --https-port) https_port=$2 ;;
        --version) version=$2; requested_version=$2 ;;
        --github-proxy) gh_proxy=$2 ;;
        --install-dir) install_dir=$2 ;;
      esac
      shift 2 ;;
    --*) die "Unknown option: $1" ;;
    *)
      [[ -z $domain ]] || die "Unexpected extra argument: $1"
      domain=$1
      shift ;;
  esac
done

[[ $(uname -s) == Linux && $EUID -eq 0 ]] || die 'Run as root (with sudo) on Linux.'
[[ $mode == auto || $mode == systemd || $mode == docker ]] || die 'Mode must be auto, systemd, or docker.'
if [[ $https_port =~ ^[0-9]+$ ]] && (( https_port >= 1 && https_port <= 65535 )); then
  :
else
  die 'HTTPS port must be between 1 and 65535.'
fi
if [[ $version != latest && ! $version =~ ^v[0-9A-Za-z._-]+$ ]]; then
  die 'Version must be "latest" or a tag like v1.0.8.'
fi
if [[ -n $gh_proxy ]]; then
  gh_proxy_pattern='^https://[][a-zA-Z0-9.:-]+(/[a-zA-Z0-9._~%/-]*)?$'
  [[ $gh_proxy =~ $gh_proxy_pattern ]] || die 'Invalid --github-proxy URL (must be https://).'
  gh_proxy="${gh_proxy%/}/"
fi
if [[ ! $install_dir =~ ^/[A-Za-z0-9_./-]+$ || $(realpath -m -- "$install_dir") != "$install_dir" ]]; then
  die 'ORBISHUB_INSTALL_DIR must be a canonical absolute path.'
fi

dl_dir=
dl_stage=
staged_env=
cleanup() {
  [[ -z $dl_dir ]] || rm -rf -- "$dl_dir"
  [[ -z $dl_stage ]] || rm -f -- "$dl_stage"
  [[ -z $staged_env ]] || rm -f -- "$staged_env"
}
trap cleanup EXIT

# Resolve auto mode cleanly for upgrade/uninstall vs fresh install.
if [[ $mode == auto ]]; then
  if [[ $action != install ]]; then
    if [[ -f /etc/systemd/system/orbishub-hub.service ]]; then
      mode="systemd"
    elif [[ -f $install_dir/.env ]]; then
      mode="docker"
    elif [[ -f /etc/systemd/system/nodahub-hub.service || -f /opt/nodahub/.env ]]; then
      die 'Detected legacy NodaHub installation (nodahub-hub.service or /opt/nodahub). Please migrate to OrbisHub or pass --mode systemd|docker explicitly.'
    else
      die 'No existing OrbisHub installation detected. Pass --mode systemd or --mode docker.'
    fi
  elif command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1 && docker info >/dev/null 2>&1; then
    mode="docker"
  else
    mode="systemd"
  fi
fi

download_binary() {
  local dest="$1"
  local arch asset base expected actual
  case "$(uname -m)" in x86_64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; *) die 'Unsupported architecture' ;; esac
  for tool in curl sha256sum; do
    command -v "$tool" >/dev/null || die "Install $tool before running this installer."
  done
  asset="orbishub-linux-$arch"
  if [[ $version == latest ]]; then
    base="https://github.com/$repo/releases/latest/download"
  else
    base="https://github.com/$repo/releases/download/$version"
  fi
  dl_dir=$(mktemp -d /tmp/orbishub-hub-dl.XXXXXX)
  printf 'Downloading %s (%s)...\n' "$asset" "$version"
  # Prefer official GitHub for SHA256SUMS.txt before falling back to mirror proxy.
  if ! curl -fsSLg --connect-timeout 6 --max-time 15 --retry 2 "${base}/SHA256SUMS.txt" -o "$dl_dir/SHA256SUMS.txt"; then
    if [[ -n $gh_proxy ]]; then
      curl -fsSLg --retry 3 "${gh_proxy}${base}/SHA256SUMS.txt" -o "$dl_dir/SHA256SUMS.txt" ||
        die 'Failed to download SHA256SUMS.txt.'
    else
      die 'Failed to download SHA256SUMS.txt.'
    fi
  fi
  if [[ -n $gh_proxy ]]; then
    curl -fsSLg --retry 3 "${gh_proxy}${base}/${asset}" -o "$dl_dir/$asset" ||
      curl -fsSLg --retry 2 "${base}/${asset}" -o "$dl_dir/$asset" ||
      die "Failed to download $asset from ${gh_proxy}${base} or ${base}."
  else
    curl -fsSLg --retry 3 "${base}/${asset}" -o "$dl_dir/$asset" ||
      die "Failed to download $asset from ${base}."
  fi
  expected=$(awk -v f="$asset" '$2 == f || $2 == ("*" f) { print $1; exit }' "$dl_dir/SHA256SUMS.txt")
  [[ $expected =~ ^[0-9a-fA-F]{64}$ ]] || die "No valid SHA256 entry for $asset in SHA256SUMS.txt."
  actual=$(sha256sum "$dl_dir/$asset" | awk '{print $1}')
  [[ ${actual,,} == "${expected,,}" ]] || die "SHA256 mismatch for $asset."
  dl_stage=$(mktemp "${dest}.XXXXXX")
  install -m 0755 "$dl_dir/$asset" "$dl_stage"
  mv -f -- "$dl_stage" "$dest"
  dl_stage=
  rm -rf -- "$dl_dir"
  dl_dir=
}

read_hub_address() {
  check_host=127.0.0.1
  check_port=8080
  if [[ -r /etc/orbishub-hub.env ]]; then
    while IFS='=' read -r key value || [[ -n $key ]]; do
      value=${value%$'\r'}
      case "$value" in \"*\"|\'*\') value=${value:1:-1} ;; esac
      case "$key" in
        ORBISHUB_HOST) check_host=${value:-127.0.0.1} ;;
        ORBISHUB_PORT) check_port=${value:-8080} ;;
      esac
    done < /etc/orbishub-hub.env
  fi
  case "$check_host" in
    0.0.0.0|::|'[::]') check_host=127.0.0.1 ;;
    '['*']') ;;
    *:*) check_host="[$check_host]" ;;
  esac
}

if [[ $action == upgrade ]]; then
  if [[ $mode == systemd ]]; then
    install -d -m 0750 -o orbishub -g orbishub /var/lib/orbishub/bin
    download_binary /var/lib/orbishub/bin/orbishub
    chown orbishub:orbishub /var/lib/orbishub/bin/orbishub
    ln -sfn /var/lib/orbishub/bin/orbishub /usr/local/bin/orbishub
    if grep -q '^ExecStart=/usr/local/bin/orbishub ' /etc/systemd/system/orbishub-hub.service 2>/dev/null; then
      sed -i 's|^ExecStart=/usr/local/bin/orbishub |ExecStart=/var/lib/orbishub/bin/orbishub |' /etc/systemd/system/orbishub-hub.service
      systemctl daemon-reload
    fi
    systemctl restart orbishub-hub.service
    read_hub_address
    for ((attempt=1; attempt<=15; attempt++)); do
      if curl -fsSg --max-time 2 "http://${check_host}:${check_port}/healthz"; then
        echo
        break
      fi
      (( attempt < 15 )) || die 'OrbisHub health check failed after 15 attempts.'
      sleep 1
    done
    printf 'OrbisHub (systemd) upgraded successfully.\n'
  else
    [[ -f $install_dir/.env && -f $install_dir/deploy/docker-compose.quickstart.yml ]] ||
      die "No Docker quickstart installation found in $install_dir."
    # Serialize image selection, rollout and commit across simultaneous upgrades.
    exec {upgrade_lock}<"$install_dir"
    flock -x "$upgrade_lock"
    env_file="$install_dir/.env"
    selected_image=${ORBISHUB_IMAGE:-}
    if [[ -n $requested_version ]]; then
      selected_image="ghcr.io/amilokane/orbishub:${version}"
    elif [[ -z $selected_image ]] && grep -Eq '^ORBISHUB_IMAGE=ghcr\.io/amilokane/orbishub:' "$env_file"; then
      selected_image="ghcr.io/amilokane/orbishub:latest"
    fi
    if [[ -n $selected_image ]]; then
      [[ $selected_image =~ ^[A-Za-z0-9][A-Za-z0-9._:/@-]*$ ]] || die 'Invalid Docker image reference.'
      staged_env=$(mktemp "$install_dir/.env.upgrade.XXXXXX")
      awk -v image="$selected_image" '
        /^ORBISHUB_IMAGE=/ { if (!seen++) print "ORBISHUB_IMAGE=" image; next }
        { print }
        END { if (!seen) print "ORBISHUB_IMAGE=" image }
      ' "$env_file" > "$staged_env"
      env_file=$staged_env
    fi
    # Compose reads the same environment that will be used by subsequent runs.
    # A shell override must not take precedence over an explicit --version.
    unset ORBISHUB_IMAGE
    compose=(docker compose --env-file "$env_file" -f "$install_dir/deploy/docker-compose.quickstart.yml")
    "${compose[@]}" pull
    "${compose[@]}" up -d
    if [[ -n $selected_image ]]; then
      mv -f -- "$staged_env" "$install_dir/.env"
      staged_env=
    fi
    printf 'OrbisHub (Docker) upgraded successfully.\n'
  fi
  exit 0
fi

if [[ $action == uninstall ]]; then
  if [[ $mode == systemd ]]; then
    if [[ -f /etc/systemd/system/orbishub-hub.service ]]; then
      systemctl disable --now orbishub-hub.service || true
    fi
    rm -f /etc/systemd/system/orbishub-hub.service /usr/local/bin/orbishub /var/lib/orbishub/bin/orbishub
    if [[ -f /etc/caddy/conf.d/orbishub.caddy ]]; then
      rm -f /etc/caddy/conf.d/orbishub.caddy
      if systemctl is-active --quiet caddy.service 2>/dev/null; then
        systemctl reload caddy.service || true
      fi
    fi
    systemctl daemon-reload
    printf 'OrbisHub (systemd) removed. Data (/var/lib/orbishub) and /etc/orbishub-hub.env were retained.\n'
  else
    if [[ -f $install_dir/.env && -f $install_dir/deploy/docker-compose.quickstart.yml ]]; then
      docker compose --env-file "$install_dir/.env" \
        -f "$install_dir/deploy/docker-compose.quickstart.yml" down
    fi
    printf 'OrbisHub (Docker) containers stopped. Named data volumes and %s were retained.\n' "$install_dir"
  fi
  exit 0
fi

# Fresh install
if [[ ! $domain =~ ^([A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)+[A-Za-z]{2,63}$ ]]; then
  die 'Pass a public domain name pointing to this server, for example: hub.example.com'
fi
for tool in curl openssl sha256sum realpath; do
  command -v "$tool" >/dev/null || die "Install $tool before running this installer."
done

admin_password=
public_url="https://${domain}"
if [[ $https_port != 443 ]]; then
  public_url="https://${domain}:${https_port}"
fi

if [[ $mode == systemd ]]; then
  [[ ! -f /etc/systemd/system/orbishub-hub.service ]] ||
    die 'orbishub-hub.service already exists. Use --upgrade to update.'
  if ! id orbishub >/dev/null 2>&1; then
    useradd --system --user-group --no-create-home --shell /usr/sbin/nologin orbishub
  fi
  install -d -m 0700 -o orbishub -g orbishub /var/lib/orbishub
  install -d -m 0750 -o orbishub -g orbishub /var/lib/orbishub/bin
  download_binary /var/lib/orbishub/bin/orbishub
  chown orbishub:orbishub /var/lib/orbishub/bin/orbishub
  ln -sfn /var/lib/orbishub/bin/orbishub /usr/local/bin/orbishub
  if [[ ! -e /etc/orbishub-hub.env ]]; then
    if [[ ! -s /var/lib/orbishub/orbishub.db && ! -s /var/lib/orbishub/nodahub.db ]]; then
      admin_password=$(openssl rand -hex 24)
    fi
    cat > /etc/orbishub-hub.env <<EOF
ORBISHUB_HOST=127.0.0.1
ORBISHUB_PORT=8080
ORBISHUB_DATA_DIR=/var/lib/orbishub
ORBISHUB_ADMIN_USER=admin
ORBISHUB_ADMIN_PASS=$admin_password
ORBISHUB_TRUST_PROXY=true
ORBISHUB_TRUSTED_PROXIES=127.0.0.1/32,::1/128
EOF
    chmod 0600 /etc/orbishub-hub.env
    chown root:root /etc/orbishub-hub.env
  fi
  read_hub_address
  cat > /etc/systemd/system/orbishub-hub.service <<'UNIT'
[Unit]
Description=OrbisHub Hub
After=network-online.target
Wants=network-online.target

[Service]
User=orbishub
Group=orbishub
EnvironmentFile=/etc/orbishub-hub.env
ExecStart=/var/lib/orbishub/bin/orbishub hub
Restart=on-failure
RestartSec=2s
UMask=0077
NoNewPrivileges=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
UNIT
  chmod 0644 /etc/systemd/system/orbishub-hub.service
  systemctl daemon-reload
  systemctl enable --now orbishub-hub.service

  if ! command -v caddy >/dev/null 2>&1; then
    if command -v apt-get >/dev/null 2>&1; then
      printf 'Installing Caddy for automatic HTTPS...\n'
      DEBIAN_FRONTEND=noninteractive apt-get update -qq
      DEBIAN_FRONTEND=noninteractive apt-get install -y -qq caddy
    else
      die "Install caddy (or configure your reverse proxy manually to ${check_host}:${check_port})."
    fi
  fi
  install -d -m 0755 /etc/caddy/conf.d
  if [[ -s /etc/caddy/Caddyfile ]]; then
    cp -p /etc/caddy/Caddyfile "/etc/caddy/Caddyfile.bak.$(date +%Y%m%d-%H%M%S)"
  fi
  cat > /etc/caddy/conf.d/orbishub.caddy <<EOF
${domain}:${https_port} {
	encode zstd gzip
	reverse_proxy ${check_host}:${check_port}
}
EOF
  chmod 0644 /etc/caddy/conf.d/orbishub.caddy
  if [[ ! -s /etc/caddy/Caddyfile ]]; then
    printf '%s\n' 'import /etc/caddy/conf.d/*.caddy' > /etc/caddy/Caddyfile
    chmod 0644 /etc/caddy/Caddyfile
  elif ! grep -Eq '^import[[:space:]]+/etc/caddy/conf\.d/\*\.caddy[[:space:]]*(#.*)?$' /etc/caddy/Caddyfile; then
    printf '\n%s\n' 'import /etc/caddy/conf.d/*.caddy' >> /etc/caddy/Caddyfile
  fi
  systemctl enable --now caddy.service
  systemctl reload caddy.service || systemctl restart caddy.service
else
  command -v docker >/dev/null || die 'Install docker before running in docker mode (or pass --mode systemd).'
  docker compose version >/dev/null 2>&1 || die 'Install Docker Compose v2.'
  docker info >/dev/null 2>&1 || die 'Start the Docker daemon.'
  [[ ! -e $install_dir ]] || die "$install_dir already exists. Use --upgrade or choose another --install-dir."

  if [[ $version != latest ]]; then
    image="ghcr.io/amilokane/orbishub:${version}"
  fi
  install_id=$(printf '%s' "$install_dir" | sha256sum | cut -c1-12)
  install -d -m 0750 "$install_dir/deploy"
  admin_password=$(openssl rand -hex 24)
  cat > "$install_dir/.env" <<EOF
ORBISHUB_DOMAIN=$domain
ORBISHUB_HTTPS_PORT=$https_port
ORBISHUB_ADMIN_PASS=$admin_password
ORBISHUB_INSTALL_DIR=$install_dir
ORBISHUB_INSTALL_ID=$install_id
ORBISHUB_IMAGE=$image
EOF
  chmod 0600 "$install_dir/.env"
  cat > "$install_dir/deploy/Caddyfile" <<'EOF'
{$ORBISHUB_DOMAIN}:{$ORBISHUB_HTTPS_PORT:443} {
	encode zstd gzip
	reverse_proxy hub:8080
}
EOF
  chmod 0644 "$install_dir/deploy/Caddyfile"
  cat > "$install_dir/deploy/docker-compose.quickstart.yml" <<'EOF'
name: orbishub-${ORBISHUB_INSTALL_ID:?Set ORBISHUB_INSTALL_ID in .env}

services:
  hub:
    image: ${ORBISHUB_IMAGE:-ghcr.io/amilokane/orbishub:latest}
    restart: unless-stopped
    ports:
      - "127.0.0.1:8080:8080"
    environment:
      ORBISHUB_ADMIN_PASS: ${ORBISHUB_ADMIN_PASS:?Set ORBISHUB_ADMIN_PASS in .env}
      ORBISHUB_TRUST_PROXY: "true"
    volumes:
      - hub-data:/data
    healthcheck:
      test: ["CMD-SHELL", "wget -qO- http://127.0.0.1:8080/healthz >/dev/null 2>&1 || exit 1"]
      interval: 15s
      timeout: 5s
      retries: 3
      start_period: 10s

  caddy:
    image: caddy:2-alpine
    restart: unless-stopped
    depends_on:
      hub:
        condition: service_healthy
    environment:
      ORBISHUB_DOMAIN: ${ORBISHUB_DOMAIN:?Set ORBISHUB_DOMAIN in .env}
      ORBISHUB_HTTPS_PORT: ${ORBISHUB_HTTPS_PORT:-443}
    ports:
      - "80:80"
      - "${ORBISHUB_HTTPS_PORT:-443}:${ORBISHUB_HTTPS_PORT:-443}"
      - "${ORBISHUB_HTTPS_PORT:-443}:${ORBISHUB_HTTPS_PORT:-443}/udp"
    volumes:
      - ${ORBISHUB_INSTALL_DIR:?Set ORBISHUB_INSTALL_DIR in .env}/deploy/Caddyfile:/etc/caddy/Caddyfile:ro
      - caddy-data:/data
      - caddy-config:/config

volumes:
  hub-data:
  caddy-data:
  caddy-config:
EOF
  printf 'Pulling prebuilt OrbisHub image (%s) and starting HTTPS reverse proxy...\n' "$image"
  docker compose --env-file "$install_dir/.env" \
    -f "$install_dir/deploy/docker-compose.quickstart.yml" pull
  docker compose --env-file "$install_dir/.env" \
    -f "$install_dir/deploy/docker-compose.quickstart.yml" up -d
fi

print_login() {
  if [[ -n $admin_password ]]; then
    printf 'Save the initial password for admin now: %s\n' "$admin_password"
  else
    printf 'Use your existing administrator credentials. For a new database with a retained environment, check /etc/orbishub-hub.env or the Hub service log.\n'
  fi
}

ready=false
for _ in {1..30}; do
  if curl -fsS --connect-timeout 5 --max-time 10 "${public_url}/healthz" >/dev/null; then
    ready=true
    break
  fi
  sleep 3
done
if [[ $ready != true ]]; then
  printf 'Hub and Caddy are running, but HTTPS health check did not pass yet. Check DNS and inbound ports 80/%s.\n' "$https_port" >&2
  print_login >&2
  exit 1
fi

printf 'OrbisHub is ready (%s mode).\n' "$mode"
print_login
printf 'HTTPS health check passed. Sign in at %s\n' "$public_url"
if [[ $https_port != 443 ]]; then
  printf 'Port 443 is free for a co-located proxy node. Set hub_public_url to %s in Settings.\n' "$public_url"
fi
