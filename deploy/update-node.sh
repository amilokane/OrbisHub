#!/usr/bin/env bash
# Root-owned, fixed-purpose systemd oneshot. The request contains only a release tag.
set -euo pipefail
umask 077
state=/var/lib/orbishub-host
helper=/usr/local/libexec/orbishub-host
agent=/usr/local/libexec/orbishub-agent-managed
request=$state/update.request
result=$state/update.result
backup=$state/upgrade-backup
ready=/run/orbishub-agent/connected
stage=
release=unknown

host_ready() {
  [[ -S /run/orbishub-host/control.sock ]] && systemctl is-active --quiet orbishub-host.service
}

restart_pair() {
  local expected=$1 attempt
  systemctl restart orbishub-host.service || return 1
  for attempt in {1..20}; do
    if host_ready; then break; fi
    sleep 1 || return 1
  done
  host_ready || return 1
  rm -f "$ready" || return 1
  systemctl restart orbishub-agent.service || return 1
  for attempt in {1..60}; do
    if [[ -f $ready && $(cat "$ready") == "${expected#v}" ]] &&
       systemctl is-active --quiet orbishub-agent.service && host_ready; then
      return 0
    fi
    sleep 1 || return 1
  done
  return 1
}

rollback() {
  local previous
  install -m 0755 "$backup/helper" "$helper.next" || return 1
  install -m 0755 "$backup/agent" "$agent.next" || return 1
  previous=$("$agent.next" version | awk '{print $1}') || return 1
  [[ -n $previous ]] || return 1
  mv -f "$helper.next" "$helper" || return 1
  mv -f "$agent.next" "$agent" || return 1
  cmp -s "$backup/helper" "$helper" || return 1
  cmp -s "$backup/agent" "$agent" || return 1
  restart_pair "$previous" || return 1
}

finish() {
  local rc=$?
  trap - EXIT
  set +e
  if ((rc != 0)); then
    if [[ -f $backup/pending ]]; then
      if rollback && rm -f "$backup/pending"; then
        echo "rolled_back $release" > "$result"
      else
        echo "rollback_failed $release" > "$result"
      fi
    else
      echo "failed $release" > "$result"
    fi
  fi
  [[ -z $stage ]] || rm -rf -- "$stage"
  rm -f "$request"
  exit "$rc"
}
# Serialize with install-agent.sh so manual reinstalls and managed upgrades never overlap.
exec 7>/run/orbishub-agent-install.lock
flock -n 7 || exit 1
trap finish EXIT
trap 'exit 1' TERM INT

[[ ! -f $backup/pending ]] || exit 1
read -r release < "$request"
[[ $release =~ ^v[0-9]+[.][0-9]+[.][0-9]+$ ]] || exit 1
case $(uname -m) in
  x86_64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) exit 1 ;;
esac
asset=orbishub-linux-$arch
base="https://github.com/amilokane/OrbisHub/releases/download/$release"
stage=$(mktemp -d "$state/release.XXXXXX")
curl -fsSL --proto '=https' --max-time 30 "$base/SHA256SUMS.txt" -o "$stage/sums"
expected=$(awk -v f="$asset" '$2 == f || $2 == ("*" f) { print $1; exit }' "$stage/sums")
[[ $expected =~ ^[0-9a-fA-F]{64}$ ]] || exit 1
proxy=
if [[ -f $state/download-proxy ]]; then read -r proxy < "$state/download-proxy"; fi
if [[ -n $proxy ]]; then
  curl -fsSL --proto '=https' --max-time 120 "$proxy$base/$asset" -o "$stage/binary" ||
    curl -fsSL --proto '=https' --max-time 120 "$base/$asset" -o "$stage/binary"
else
  curl -fsSL --proto '=https' --max-time 120 "$base/$asset" -o "$stage/binary"
fi
printf '%s  %s\n' "$expected" "$stage/binary" | sha256sum -c -
chmod 0700 "$stage/binary"
[[ $("$stage/binary" version | awk '{print $1}') == "${release#v}" ]] || exit 1
# Older binaries cannot serve the new restricted socket.
[[ $("$stage/binary" --help) == *host-helper* ]] || exit 1
required=$(( $(stat -c %s "$helper") + $(stat -c %s "$agent") + 2 * $(stat -c %s "$stage/binary") ))
for filesystem in "$state" /usr/local/libexec; do
  available=$(df -Pk "$filesystem" | awk 'END {print $4}')
  (( available * 1024 > required )) || exit 1
done
install -d -m 0700 "$backup"
cp "$agent" "$backup/agent"
cp "$helper" "$backup/helper"
touch "$backup/pending"
install -m 0755 "$stage/binary" "$helper.next"
install -m 0755 "$stage/binary" "$agent.next"
mv -f "$helper.next" "$helper"
[[ $("$helper" version | awk '{print $1}') == "${release#v}" ]] || exit 1
mv -f "$agent.next" "$agent"
restart_pair "$release"
echo "applied $release" > "$result"
rm -f "$backup/pending"
