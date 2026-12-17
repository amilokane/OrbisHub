#!/usr/bin/env bash
set -euo pipefail
umask 077

die() { echo "$*" >&2; exit 1; }
usage() { echo 'install-agent.sh [--bin FILE | --version VER] [--github-proxy URL] [--hub-url URL --node-token TOKEN [--data-dir DIR]] | --uninstall'; }
repo="amilokane/OrbisHub"
unit=/etc/systemd/system/orbishub-agent.service
conf=/etc/orbishub-agent.env
target=/var/lib/orbishub-agent/bin/orbishub-agent
symlink=/usr/local/bin/orbishub-agent
bin= version=latest gh_proxy= url= token= data= uninstall=false
while (($#)); do
  case "$1" in
    --help|-h) usage; exit 0 ;;
    --uninstall) uninstall=true; shift ;;
    --bin|--version|--github-proxy|--hub-url|--node-token|--data-dir)
      [[ $# -ge 2 && -n $2 && $2 != --* ]] || die "Missing value for $1"
      case "$1" in
        --bin) bin=$2 ;; --version) version=$2 ;; --github-proxy) gh_proxy=$2 ;;
        --hub-url) url=$2 ;; --node-token) token=$2 ;; --data-dir) data=$2 ;;
      esac
      shift 2 ;;
    *) usage >&2; exit 2 ;;
  esac
done
[[ $(uname -s) == Linux && $EUID == 0 ]] || die 'Run as root on Linux with systemd'
if $uninstall; then
  if [[ -f $unit ]]; then systemctl disable --now orbishub-agent.service; fi
  rm -f -- "$unit" "$conf" "$target" "$symlink"
  systemctl daemon-reload
  echo 'Agent removed. Service account and data directory retained.'; exit 0
fi
case "$(uname -m)" in x86_64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; *) die 'Unsupported architecture' ;; esac
if [[ -n $url || -n $token || -n $data || ! -f $conf ]]; then
  data=${data:-/var/lib/orbishub-agent}
  url_pattern='^(https?|wss?)://[][a-zA-Z0-9.:-]+(/[-a-zA-Z0-9_.~%/]*)?$'
  [[ $url =~ $url_pattern ]] || die 'Expected Hub base URL without credentials or query'
  [[ $token =~ ^[a-zA-Z0-9_.-]+$ ]] || die 'Invalid or missing node token'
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
cleanup() {
  [[ -z $dl_dir ]] || rm -rf -- "$dl_dir"
  [[ -z $stage ]] || rm -f -- "$stage"
  [[ -z $envtmp ]] || rm -f -- "$envtmp"
}
trap cleanup EXIT
if [[ -z $bin ]]; then
  local_bin=""
  if [[ -f $0 ]]; then
    local_bin="$(dirname "$0")/orbishub-linux-$arch"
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
    # Prefer official GitHub for SHA256SUMS.txt before falling back to mirror proxy.
    if ! curl -fsSLg --connect-timeout 6 --max-time 15 --retry 2 "${base}/SHA256SUMS.txt" -o "$dl_dir/SHA256SUMS.txt"; then
      if [[ -n $gh_proxy ]]; then
        curl -fsSLg --retry 3 "${gh_proxy}${base}/SHA256SUMS.txt" -o "$dl_dir/SHA256SUMS.txt" ||
          die "Failed to download SHA256SUMS.txt."
      else
        die "Failed to download SHA256SUMS.txt."
      fi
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
install -d -m 0750 -o orbishub-agent -g orbishub-agent /var/lib/orbishub-agent/bin
install -d /usr/local/bin
stage=$(mktemp "${target}.XXXXXX")
envtmp=$(mktemp "${conf}.XXXXXX")
install -m 0755 -o orbishub-agent -g orbishub-agent -- "$bin" "$stage"
mv -f -- "$stage" "$target"
ln -sfn "$target" "$symlink"
if [[ -n $data ]]; then
  printf 'ORBISHUB_HUB_URL=%s\nORBISHUB_NODE_TOKEN=%s\nORBISHUB_DATA_DIR=%s\n' "$url" "$token" "$data" > "$envtmp"
  mv -f -- "$envtmp" "$conf"
fi
cat > "$unit" <<'UNIT'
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
ExecStart=/var/lib/orbishub-agent/bin/orbishub-agent agent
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
systemctl restart orbishub-agent.service
systemctl --no-pager status orbishub-agent.service
