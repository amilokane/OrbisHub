#!/usr/bin/env bash
set -euo pipefail
umask 077

usage() { echo 'install-host.sh [--bin FILE] [--group GROUP] | --uninstall'; }
die() { echo "$*" >&2; exit 1; }
bin=/usr/local/libexec/orbishub-agent-managed
group=orbishub-agent
unit=/etc/systemd/system/orbishub-host.service
target=/usr/local/libexec/orbishub-host
state=/var/lib/orbishub-host
remove=false
managed=false
while (($#)); do
  case "$1" in
    --help|-h) usage; exit 0 ;;
    --uninstall) remove=true; shift ;;
    --managed) managed=true; shift ;;
    --bin|--group)
      [[ $# -ge 2 && -n $2 && $2 != --* ]] || die "Missing value for $1"
      if [[ $1 == --bin ]]; then bin=$2; else group=$2; fi
      shift 2 ;;
    *) usage >&2; exit 2 ;;
  esac
done
[[ $(uname -s) == Linux && $EUID == 0 ]] || die 'Run as root on Linux with systemd'
exec 8>/run/orbishub-host-install.lock
flock -n 8 || die 'Host installation already in progress'
legacy=
for name in orbishub-tuning nodahub-tuning; do
  old=/var/lib/$name
  if [[ -f /etc/systemd/system/$name.service ]]; then
    [[ -z $legacy ]] || die 'Multiple legacy host services found. Check their ownership before migrating.'
    legacy=$name
  fi
  if [[ ! -f /etc/systemd/system/$name.service && -f $old/state.json && ! -f $state/migrating && ! -f $unit ]]; then
    die "Found an unowned journal in $old. Restore the previous service definition before migration."
  fi
  if ! $managed && [[ -f $old/managed-agent ]]; then die 'Use the full Agent installer to migrate this managed host'; fi
  [[ ! -e $old/update.request && ! -e $old/upgrade-backup/pending ]] || die 'Finish the previous managed upgrade first'
done
[[ ! -e $state/update.request && ! -e $state/upgrade-backup/pending ]] || die 'Finish the previous managed upgrade first'
if ! $managed && [[ -f $state/managed-agent ]]; then die 'Manage this service through the Agent installer'; fi
if $remove; then
  [[ ! -f $state/migrating ]] || die 'Complete host migration before removal'
  [[ -z $legacy ]] || die 'Migrate the old service with the Agent installer before removal'
  if [[ -f $unit ]]; then systemctl disable --now orbishub-host.service; fi
  if [[ -f $state/state.json ]] && ! "$target" host-helper --clear-rules; then
    [[ ! -f $unit ]] || systemctl enable --now orbishub-host.service
    die 'Could not clear port hopping rules. Host service retained.'
  fi
  rm -f -- "$unit" "$target"
  systemctl daemon-reload
  exit 0
fi
[[ $group =~ ^[a-z_][a-z0-9_-]*$ ]] && getent group "$group" >/dev/null || die 'Specify an existing local Agent access group'
[[ -f $bin ]] || die 'Supply the trusted Linux OrbisHub executable via --bin or use /install/agent.sh --host-only'
install -d -o root -g root -m 0755 /usr/local/libexec
install -d -o root -g root -m 0700 /var/lib/orbishub-host
stage=$(mktemp "${target}.XXXXXX")
unitstage=$(mktemp "${unit}.XXXXXX")
previous=$(mktemp -d "$state/install.XXXXXX")
committed=false
switched=false
old_enabled=false
old_active=false
locked=false
cleanup_host() {
  local rc=$?
  trap - EXIT
  set +e
  rm -f -- "$stage" "$unitstage"
  if ! $committed && $switched; then
    systemctl disable --now orbishub-host.service
    if [[ -z $legacy && -f $previous/unit && -f $previous/helper ]]; then
      install -m 0644 "$previous/unit" "$unit"
      install -m 0755 "$previous/helper" "$target"
      systemctl daemon-reload
      systemctl enable --now orbishub-host.service
    else
      rm -f -- "$unit" "$target"
      systemctl daemon-reload
    fi
  fi
  if ! $committed && [[ -n $legacy ]]; then
    if $locked; then flock -u 9; fi
    if [[ -f $previous/disabled.service ]]; then
      mv -f "$previous/disabled.service" "/etc/systemd/system/$legacy.service"
      systemctl daemon-reload
    fi
    if $old_enabled; then systemctl enable "$legacy.service"; fi
    if $old_active; then systemctl start "$legacy.service"; fi
  fi
  if $committed && [[ -z $legacy ]]; then rm -rf -- "$previous"; fi
  exit "$rc"
}
trap cleanup_host EXIT
install -o root -g root -m 0755 "$bin" "$stage"
[[ $("$stage" --help) == *host-helper* ]] || die 'Use a release with host-helper support (v1.6.9 or later)'
cat > "$unitstage" <<UNIT
[Unit]
Description=OrbisHub port hopping and managed Agent updates
After=network-online.target
Wants=network-online.target

[Service]
User=root
Group=$group
ExecStart=/usr/local/libexec/orbishub-host host-helper
RuntimeDirectory=orbishub-host
RuntimeDirectoryMode=0750
RuntimeDirectoryPreserve=yes
Restart=on-failure
RestartSec=2
UMask=0077
NoNewPrivileges=true
CapabilityBoundingSet=CAP_NET_ADMIN CAP_NET_RAW
ProtectSystem=strict
ReadWritePaths=/var/lib/orbishub-host /run/orbishub-host
ProtectKernelTunables=true
SystemCallFilter=~@module
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
RestrictAddressFamilies=AF_UNIX AF_NETLINK AF_INET AF_INET6

[Install]
WantedBy=multi-user.target
UNIT
chmod 0644 "$unitstage"
if [[ -f $unit && -f $target ]]; then
  cp -p "$unit" "$previous/unit"
  cp -p "$target" "$previous/helper"
fi
if [[ -n $legacy ]]; then
  old=/var/lib/$legacy
  [[ -e $state/migrating || ( ! -f $unit && ! -f $state/state.json ) ]] || die 'Separate host services exist. Check ownership before migration.'
  if systemctl is-enabled --quiet "$legacy.service"; then old_enabled=true; fi
  if systemctl is-active --quiet "$legacy.service"; then old_active=true; fi
  cp -p "/etc/systemd/system/$legacy.service" "$previous/legacy.service"
  if [[ -f /usr/local/libexec/$legacy ]]; then cp -p "/usr/local/libexec/$legacy" "$previous/legacy-helper"; fi
  if [[ -f $old/state.json ]]; then cp -p "$old/state.json" "$previous/before-stop.json"; fi
  # Stop triggers recovery of any unfinished changes, without the old uninstall rollback.
  systemctl stop "$legacy.service"
  install -d -m 0700 "$old"
  exec 9>"$old/lock"
  flock -n 9 || die 'Old host service is busy'
  locked=true
  [[ ! -e $old/update.request && ! -e $old/upgrade-backup/pending ]] || die 'Managed update in progress'
  printf '%s\n' "$legacy" > "$state/migrating"
  if [[ -f $unit ]]; then systemctl stop orbishub-host.service; fi
  for item in state.json download-proxy update.result managed-agent preexisting-helper; do
    if [[ -f $old/$item ]]; then
      install -m 0600 "$old/$item" "$state/$item.next"
      mv -f "$state/$item.next" "$state/$item"
    fi
  done
  # Use a private copy for migration. A failed attempt leaves the old journal intact.
  if [[ -f $state/state.json.pre-1.6.9 ]]; then mv "$state/state.json.pre-1.6.9" "$previous/journal"; fi
  "$stage" host-helper --migrate
  systemctl disable "$legacy.service"
elif [[ -f $unit ]]; then
  switched=true
  systemctl stop orbishub-host.service
  [[ ! -e $state/update.request && ! -e $state/upgrade-backup/pending ]] || die 'Managed update in progress'
fi
switched=true
mv -f "$stage" "$target"
mv -f "$unitstage" "$unit"
systemctl daemon-reload
systemctl enable orbishub-host.service
systemctl restart orbishub-host.service
for attempt in {1..15}; do
  if [[ -S /run/orbishub-host/control.sock ]] && systemctl is-active --quiet orbishub-host.service; then
    if [[ -n $legacy ]]; then
      printf '%s\n' "$previous" > "$state/legacy-backup"
      mv -f "/etc/systemd/system/$legacy.service" "$previous/disabled.service"
      exec 9>&-
      echo "Previous host service saved in $previous. Confirm any desired persistent sysctls before reboot."
    fi
    committed=true
    if ! $managed && [[ -f $state/migrating && -f $state/legacy-backup ]]; then
      read -r name < "$state/migrating"
      read -r saved < "$state/legacy-backup"
      if [[ -d /var/lib/$name ]]; then mv "/var/lib/$name" "$saved/legacy-state"; fi
      rm -f -- "$state/migrating" "$state/legacy-backup"
    fi
    systemctl daemon-reload
    exit 0
  fi
  sleep 1
done
die 'Host socket unavailable. Check journalctl -u orbishub-host.'
