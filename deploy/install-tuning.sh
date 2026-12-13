#!/usr/bin/env bash
set -euo pipefail
umask 077

usage() { echo 'install-tuning.sh [--bin FILE] [--group GROUP] | --uninstall'; }
die() { echo "$*" >&2; exit 1; }
bin=/usr/local/bin/orbishub-agent
group=orbishub-agent
unit=/etc/systemd/system/orbishub-tuning.service
target=/usr/local/libexec/orbishub-tuning
remove=false
while (($#)); do
  case "$1" in
    --help|-h) usage; exit 0 ;;
    --uninstall) remove=true; shift ;;
    --bin|--group)
      [[ $# -ge 2 && -n $2 && $2 != --* ]] || die "Missing value for $1"
      if [[ $1 == --bin ]]; then bin=$2; else group=$2; fi
      shift 2 ;;
    *) usage >&2; exit 2 ;;
  esac
done
[[ $(uname -s) == Linux && $EUID == 0 ]] || die 'Run as root on Linux with systemd'
if $remove; then
  if [[ -f $unit ]]; then systemctl disable --now orbishub-tuning.service; fi
  # Keep the service available if restoration detects drift and needs attention.
  if [[ -x $target ]]; then
    if ! "$target" tuning-helper --restore-on-uninstall; then
      [[ ! -f $unit ]] || systemctl enable --now orbishub-tuning.service
      die 'Could not restore host settings. Inspect the helper journal before retrying.'
    fi
  fi
  rm -f -- "$unit" "$target"
  systemctl daemon-reload
  echo 'Host tuning service removed. Its local operation journal is retained.'
  exit 0
fi
[[ $group =~ ^[a-z_][a-z0-9_-]*$ ]] && getent group "$group" >/dev/null || die 'Specify an existing local Agent access group'
[[ -f $bin ]] || die 'Supply the trusted Linux OrbisHub executable via --bin'
for tool in tc ip; do command -v "$tool" >/dev/null || die "Install iproute2 ($tool required)"; done
install -d -o root -g root -m 0755 /usr/local/libexec
install -d -o root -g root -m 0700 /var/lib/orbishub-tuning
stage=$(mktemp "${target}.XXXXXX")
unitstage=$(mktemp "${unit}.XXXXXX")
trap 'rm -f -- "$stage" "$unitstage"' EXIT
install -o root -g root -m 0755 "$bin" "$stage"
cat > "$unitstage" <<UNIT
[Unit]
Description=OrbisHub host network tuning helper
After=network-online.target
Wants=network-online.target

[Service]
User=root
Group=$group
ExecStart=/usr/local/libexec/orbishub-tuning tuning-helper
RuntimeDirectory=orbishub-tuning
RuntimeDirectoryMode=0750
Restart=on-failure
RestartSec=2
UMask=0077
NoNewPrivileges=true
CapabilityBoundingSet=CAP_NET_ADMIN CAP_NET_RAW
ProtectSystem=strict
ReadWritePaths=/var/lib/orbishub-tuning /run/orbishub-tuning
ProtectKernelTunables=false
# Read installed module names to detect BBR on modular kernels. Explicit
# loading is prohibited; writing the allowlisted sysctl may autoload BBR.
SystemCallFilter=~@module
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
RestrictAddressFamilies=AF_UNIX AF_NETLINK AF_INET AF_INET6

[Install]
WantedBy=multi-user.target
UNIT
chmod 0644 "$unitstage"
mv -f "$stage" "$target"
mv -f "$unitstage" "$unit"
systemctl daemon-reload
systemctl enable orbishub-tuning.service
systemctl restart orbishub-tuning.service
systemctl --no-pager status orbishub-tuning.service
