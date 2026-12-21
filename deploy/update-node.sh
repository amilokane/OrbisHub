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

finish() {
  local rc=$?
  trap - EXIT
  set +e
  if ((rc != 0)); then
    echo "failed $release" > "$result"
    if [[ -f $backup/pending ]]; then
      install -m 0755 "$backup/helper" "$helper.next"
      install -m 0755 "$backup/agent" "$agent.next"
      mv -f "$helper.next" "$helper"
      mv -f "$agent.next" "$agent"
      systemctl restart orbishub-host.service
      systemctl restart orbishub-agent.service
      rm -f "$backup/pending"
      echo "rolled_back $release" > "$result"
    fi
  fi
  [[ -z $stage ]] || rm -rf -- "$stage"
  rm -f "$request"
  exit "$rc"
}
trap finish EXIT
trap 'exit 1' TERM INT

# Serialize with install-agent.sh so manual reinstalls and managed upgrades never overlap.
exec 7>/run/orbishub-agent-install.lock
flock -n 7 || exit 1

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
systemctl restart orbishub-host.service
for attempt in {1..20}; do
  if [[ -S /run/orbishub-host/control.sock ]] && systemctl is-active --quiet orbishub-host.service; then break; fi
  sleep 1
done
[[ -S /run/orbishub-host/control.sock ]] || exit 1
systemctl is-active --quiet orbishub-host.service || exit 1
[[ $("$helper" version | awk '{print $1}') == "${release#v}" ]] || exit 1
rm -f "$ready"
mv -f "$agent.next" "$agent"
systemctl restart orbishub-agent.service
for attempt in {1..60}; do
  if [[ -f $ready ]] && [[ $(cat "$ready") == "${release#v}" ]] && systemctl is-active --quiet orbishub-host.service; then
    echo "applied $release" > "$result"
    rm -f "$backup/pending"
    exit 0
  fi
  sleep 1
done
exit 1
