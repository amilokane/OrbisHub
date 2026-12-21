#!/usr/bin/env bash
set -euo pipefail
umask 077

die() { echo "$*" >&2; exit 1; }
usage() { echo 'install-agent.sh [--bin FILE | --version VER] [--host-only] [--github-proxy URL] [--hub-url URL (--enroll-code CODE | --node-token TOKEN) [--data-dir DIR]] | --uninstall'; }
repo="amilokane/OrbisHub"
unit=/etc/systemd/system/orbishub-agent.service
conf=/etc/orbishub-agent.env
target=/var/lib/orbishub-agent/bin/orbishub-agent
symlink=/usr/local/bin/orbishub-agent
host_only=false
managed=/usr/local/libexec/orbishub-agent-managed
state=/var/lib/orbishub-host
bundled=false # INSTALLER_MODE
script_dir=
if ! $bundled && [[ -n ${BASH_SOURCE[0]:-} && -f ${BASH_SOURCE[0]} ]]; then
  script_dir=$(dirname -- "${BASH_SOURCE[0]}")
fi
install_host() {
  if [[ -n $script_dir ]]; then
    bash "$script_dir/install-host.sh" "$@"
  else
    bash -s -- "$@" <<'HOST_INSTALLER'
# INSERT_HOST_INSTALLER
exit 1
HOST_INSTALLER
  fi
}
write_updater() {
  if [[ -n $script_dir ]]; then
    cat "$script_dir/update-node.sh"
  else
    cat <<'NODE_UPDATER'
# INSERT_NODE_UPDATER
NODE_UPDATER
  fi
}
bin= version=latest gh_proxy= url= token= enroll_code= data= uninstall=false
while (($#)); do
  case "$1" in
    --help|-h) usage; exit 0 ;;
    --uninstall) uninstall=true; shift ;;
    --host-only) host_only=true; shift ;;
    --bin|--version|--github-proxy|--hub-url|--node-token|--enroll-code|--data-dir)
      [[ $# -ge 2 && -n $2 && $2 != --* ]] || die "Missing value for $1"
      case "$1" in
        --bin) bin=$2 ;; --version) version=$2 ;; --github-proxy) gh_proxy=$2 ;;
        --hub-url) url=$2 ;; --node-token) token=$2 ;; --enroll-code) enroll_code=$2 ;; --data-dir) data=$2 ;;
      esac
      shift 2 ;;
    *) usage >&2; exit 2 ;;
  esac
done
[[ $(uname -s) == Linux && $EUID == 0 ]] || die 'Run as root on Linux with systemd'
exec 7>/run/orbishub-agent-install.lock
flock -n 7 || die 'Agent installation already in progress'
for dir in "$state" /var/lib/orbishub-tuning /var/lib/nodahub-tuning; do
  [[ ! -e $dir/update.request && ! -e $dir/upgrade-backup/pending ]] || die 'A managed update is in progress'
done
if $uninstall; then
  if [[ -f /etc/systemd/system/orbishub-tuning.service || -f /etc/systemd/system/nodahub-tuning.service ]]; then die 'Migrate the legacy Agent before uninstalling'; fi
  if [[ -f $state/managed-agent ]]; then
    if [[ -f /etc/systemd/system/orbishub-update.path ]]; then systemctl disable --now orbishub-update.path; fi
    if [[ ! -f $state/preexisting-helper && -f /etc/systemd/system/orbishub-host.service ]] && ! install_host --managed --uninstall; then
      systemctl enable --now orbishub-update.path
      die 'Host cleanup failed. Agent and journal retained.'
    fi
    rm -f "$state/managed-agent" "$state/preexisting-helper" "$managed" /usr/local/libexec/orbishub-update /etc/systemd/system/orbishub-update.{path,service}
  fi
  if [[ -f $unit ]]; then systemctl disable --now orbishub-agent.service; fi
  rm -f -- "$unit" "$conf" "$target" "$symlink"
  systemctl daemon-reload
  echo 'Agent removed. Service account and data directory retained.'; exit 0
fi
case "$(uname -m)" in x86_64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; *) die 'Unsupported architecture' ;; esac
if ! $host_only && [[ -n $url || -n $token || -n $enroll_code || -n $data || ! -f $conf ]]; then
  data=${data:-/var/lib/orbishub-agent}
  url_pattern='^(https?|wss?)://[][a-zA-Z0-9.:-]+(/[-a-zA-Z0-9_.~%/]*)?$'
  [[ $url =~ $url_pattern ]] || die 'Expected Hub base URL without credentials or query'
  if [[ -n $enroll_code ]]; then
    [[ $enroll_code =~ ^[a-zA-Z0-9_.-]+$ ]] || die 'Invalid enrollment code'
  else
    [[ $token =~ ^[a-zA-Z0-9_.-]+$ ]] || die 'Invalid or missing node token'
  fi
  [[ $data =~ ^/[a-zA-Z0-9_./-]+$ && $(realpath -m -- "$data") == "$data" ]] || die 'Expected canonical absolute data directory'
fi
if [[ -n $gh_proxy ]]; then
  gh_proxy_pattern='^https://[][a-zA-Z0-9.:-]+(/[a-zA-Z0-9._~%/-]*)?$'
  [[ $gh_proxy =~ $gh_proxy_pattern ]] || die 'Invalid --github-proxy URL (must be https:// without credentials or query)'
  gh_proxy="${gh_proxy%/}/"
fi
dl_dir=
stage=
envtmp=
backup=
restore_agent=false
agent_files=("$unit" "$conf" "$managed" "$symlink" /etc/systemd/system/orbishub-update.{path,service} /usr/local/libexec/orbishub-update
  "$state/managed-agent" "$state/preexisting-helper" "$state/download-proxy")
restore_agent_files() {
  local file legacy previous
  systemctl stop orbishub-agent.service orbishub-update.path
  if [[ -f $state/migrating && -f $state/legacy-backup ]]; then
    read -r legacy < "$state/migrating"
    read -r previous < "$state/legacy-backup"
    if [[ -f $previous/disabled.service && -d /var/lib/$legacy ]]; then
      systemctl disable --now orbishub-host.service
      mv -f /etc/systemd/system/orbishub-host.service "$backup/failed-host.service"
      mv -f "$previous/disabled.service" "/etc/systemd/system/$legacy.service"
      systemctl daemon-reload
      systemctl enable --now "$legacy.service"
      rm -f "$state/legacy-backup"
    fi
  fi
  for file in "${agent_files[@]}"; do
    if [[ -e $backup/${file##*/} || -L $backup/${file##*/} ]]; then
      cp -a --remove-destination "$backup/${file##*/}" "$file"
    else
      rm -f -- "$file"
    fi
  done
  systemctl daemon-reload
  if [[ -f /etc/systemd/system/orbishub-update.path ]]; then systemctl enable --now orbishub-update.path; fi
  systemctl restart orbishub-agent.service
  echo "Agent installation failed. Check the previous service and backup in $backup before retrying." >&2
}
cleanup() {
  local rc=$?
  trap - EXIT
  set +e
  if $restore_agent; then restore_agent_files; fi
  [[ -z $dl_dir ]] || rm -rf -- "$dl_dir"
  [[ -z $stage ]] || rm -f -- "$stage"
  [[ -z $envtmp ]] || rm -f -- "$envtmp"
  exit "$rc"
}
trap cleanup EXIT
if [[ -z $bin ]]; then
  local_bin=""
  if [[ -n $script_dir && $version == latest ]]; then
    local_bin="$script_dir/orbishub-linux-$arch"
  fi
  if [[ -n $local_bin && -f $local_bin ]]; then
    bin=$local_bin
  else
    for tool in curl sha256sum; do
      command -v "$tool" >/dev/null || die "Install $tool or supply a local Linux $arch binary via --bin"
    done
    if [[ $version != latest && ! $version =~ ^v[0-9A-Za-z._-]+$ ]]; then
      die 'Version must be "latest" or a release tag like v1.0.8'
    fi
    asset="orbishub-linux-$arch"
    if [[ $version == latest ]]; then
      base="https://github.com/$repo/releases/latest/download"
    else
      base="https://github.com/$repo/releases/download/$version"
    fi
    dl_dir=$(mktemp -d /tmp/orbishub-agent-dl.XXXXXX)
    echo "Downloading $asset ($version)..."
    # Only the official manifest can authorize a privileged helper.
    if ! curl -fsSLg --connect-timeout 6 --max-time 15 --retry 2 "${base}/SHA256SUMS.txt" -o "$dl_dir/SHA256SUMS.txt"; then
      die 'Failed to verify the official release manifest.'
    fi
    if [[ -n $gh_proxy ]]; then
      curl -fsSLg --retry 3 "${gh_proxy}${base}/${asset}" -o "$dl_dir/$asset" ||
        curl -fsSLg --retry 2 "${base}/${asset}" -o "$dl_dir/$asset" ||
        die "Failed to download $asset from ${gh_proxy}${base} or ${base}. Publish a GitHub Release or pass --bin."
    else
      curl -fsSLg --retry 3 "${base}/${asset}" -o "$dl_dir/$asset" ||
        die "Failed to download $asset from ${base}. Publish a GitHub Release or pass --bin."
    fi
    expected=$(awk -v f="$asset" '$2 == f || $2 == ("*" f) { print $1; exit }' "$dl_dir/SHA256SUMS.txt")
    [[ $expected =~ ^[0-9a-fA-F]{64}$ ]] || die "No valid SHA256 entry found for $asset in SHA256SUMS.txt"
    actual=$(sha256sum "$dl_dir/$asset" | awk '{print $1}')
    [[ ${actual,,} == "${expected,,}" ]] || die "SHA256 mismatch for $asset"
    bin="$dl_dir/$asset"
  fi
fi
[[ -f $bin ]] || die "Supply a trusted Linux $arch binary via --bin"
if ! id orbishub-agent >/dev/null 2>&1; then
  useradd --system --user-group --no-create-home --shell /usr/sbin/nologin orbishub-agent
fi
if $host_only; then
  install_host --bin "$bin"
  exit 0
fi
if [[ -n $data ]]; then
  if [[ -e $data ]]; then
    [[ -d $data && $(stat -c %U "$data") == orbishub-agent ]] || die 'Existing directory must belong to orbishub-agent'
  else
    install -d -m 0700 -o orbishub-agent -g orbishub-agent "$data"
  fi
fi
if [[ ! -e /var/lib/orbishub-agent ]]; then
  install -d -m 0750 -o orbishub-agent -g orbishub-agent /var/lib/orbishub-agent
fi
install -d /usr/local/bin
runtime=
service_target=$target
if [[ -d /run/systemd/system ]]; then
  if [[ -n $script_dir && ! -r $script_dir/update-node.sh ]]; then die 'Missing deploy/update-node.sh'; fi
  standalone=false
  if [[ ! -f $state/managed-agent && ! -f /var/lib/orbishub-tuning/managed-agent && ! -f /var/lib/nodahub-tuning/managed-agent ]] &&
     [[ -f /etc/systemd/system/orbishub-host.service || -f /etc/systemd/system/orbishub-tuning.service || -f /etc/systemd/system/nodahub-tuning.service ]]; then
    standalone=true
  fi
  install -d -m 0700 -o root -g root "$state"
  if [[ -f $unit && -f $conf ]]; then
    backup=$(mktemp -d "$state/agent-install.XXXXXX")
    for file in "${agent_files[@]}"; do
      if [[ -e $file || -L $file ]]; then cp -a "$file" "$backup/"; fi
    done
  fi
  if install_host --managed --bin "$bin"; then
    if [[ -n $backup ]]; then restore_agent=true; fi
    if $standalone; then touch "$state/preexisting-helper"; fi
    if [[ -f /etc/systemd/system/orbishub-update.path ]]; then systemctl stop orbishub-update.path; fi
    write_updater > /usr/local/libexec/orbishub-update.next
    chmod 0700 /usr/local/libexec/orbishub-update.next
    mv -f /usr/local/libexec/orbishub-update.next /usr/local/libexec/orbishub-update
    if [[ -n $gh_proxy || ! -f $state/download-proxy ]]; then printf '%s\n' "$gh_proxy" > "$state/download-proxy"; fi
    cat > /etc/systemd/system/orbishub-update.path <<'PATH_UNIT'
[Unit]
Description=Watch for an authorized OrbisHub release request
[Path]
PathExists=/var/lib/orbishub-host/update.request
[Install]
WantedBy=multi-user.target
PATH_UNIT
    cat > /etc/systemd/system/orbishub-update.service <<'UPDATE_UNIT'
[Unit]
Description=Install a verified OrbisHub release
After=network-online.target
[Service]
Type=oneshot
ExecStart=/usr/local/libexec/orbishub-update
TimeoutStartSec=8min
PrivateTmp=true
UPDATE_UNIT
    chmod 0644 /etc/systemd/system/orbishub-update.{path,service}
    systemctl daemon-reload
    systemctl enable --now orbishub-update.path
    touch "$state/managed-agent"
    service_target=$managed
    runtime=RuntimeDirectory=orbishub-agent
  else
    die 'Host service installation failed. Check the service and retry.'
  fi
fi
if [[ $service_target == "$target" ]]; then
  install -d -m 0750 -o orbishub-agent -g orbishub-agent /var/lib/orbishub-agent/bin
fi
stage=$(mktemp "${service_target}.XXXXXX")
envtmp=$(mktemp "${conf}.XXXXXX")
if [[ $service_target == "$managed" ]]; then
  install -m 0755 -o root -g root -- "$bin" "$stage"
else
  install -m 0755 -o orbishub-agent -g orbishub-agent -- "$bin" "$stage"
fi
mv -f -- "$stage" "$service_target"
ln -sfn "$service_target" "$symlink"
if [[ -n $data ]]; then
  if [[ -n $enroll_code ]]; then
    printf 'ORBISHUB_HUB_URL=%s\nORBISHUB_ENROLL_CODE=%s\nORBISHUB_DATA_DIR=%s\n' "$url" "$enroll_code" "$data" > "$envtmp"
  else
    printf 'ORBISHUB_HUB_URL=%s\nORBISHUB_NODE_TOKEN=%s\nORBISHUB_DATA_DIR=%s\n' "$url" "$token" "$data" > "$envtmp"
  fi
  mv -f -- "$envtmp" "$conf"
fi
cat > "$unit" <<UNIT
[Unit]
Description=OrbisHub node agent
After=network-online.target
Wants=network-online.target

[Service]
User=orbishub-agent
Group=orbishub-agent
AmbientCapabilities=CAP_NET_RAW CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_RAW CAP_NET_BIND_SERVICE
EnvironmentFile=/etc/orbishub-agent.env
$runtime
ExecStart=$service_target agent
Restart=on-failure
RestartSec=2s
UMask=0077
PrivateTmp=true
NoNewPrivileges=true

[Install]
WantedBy=multi-user.target
UNIT
chmod 0644 "$unit"
systemctl daemon-reload
systemctl enable orbishub-agent.service
ready=/run/orbishub-agent/connected
rm -f "$ready"
systemctl restart orbishub-agent.service
if $restore_agent; then
  expected=$("$service_target" version | awk '{print $1}')
  for attempt in {1..60}; do
    if [[ -f $ready && $(cat "$ready") == "${expected#v}" && -S /run/orbishub-host/control.sock ]] &&
       systemctl is-active --quiet orbishub-agent.service && systemctl is-active --quiet orbishub-host.service &&
       systemctl is-active --quiet orbishub-update.path; then
      break
    fi
    if ((attempt == 60)); then die 'New Agent did not reconnect to Hub within 60 seconds'; fi
    sleep 1
  done
fi
restore_agent=false
if [[ -f $state/migrating && -f $state/legacy-backup ]]; then
  read -r legacy < "$state/migrating"
  read -r previous < "$state/legacy-backup"
  if [[ -d /var/lib/$legacy ]]; then mv "/var/lib/$legacy" "$previous/legacy-state"; fi
  rm -f "$state/migrating" "$state/legacy-backup"
  if [[ -n $backup ]]; then mv "$backup" "$previous/agent"; fi
elif [[ -n $backup ]]; then
  rm -rf -- "$backup"
fi
systemctl --no-pager status orbishub-agent.service
