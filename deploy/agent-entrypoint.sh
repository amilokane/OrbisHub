#!/bin/sh
set -eu
data_dir="${ORBISHUB_DATA_DIR:-/agent-data}"
if [ "$(id -u)" -eq 0 ]; then
  mkdir -p "$data_dir"
  chown -R orbishub:orbishub "$data_dir" 2>/dev/null || true
  gid=${ORBISHUB_HOST_GID:-${ORBISHUB_TUNING_GID:-}}
  case "$gid" in
    ''|0|*[!0-9]*) ;;
    *)
      group=$(awk -F: -v id="$gid" '$3 == id {print $1; exit}' /etc/group)
      if [ -z "$group" ]; then
        group=orbishub-host
        addgroup -g "$gid" "$group"
      fi
      addgroup orbishub "$group" 2>/dev/null || id -G orbishub | tr ' ' '\n' | grep -qx "$gid"
      ;;
  esac
  # Only raise ambient capabilities if the container bounding set actually permits them.
  if setpriv --reuid=orbishub --regid=orbishub --init-groups \
    --inh-caps=+net_raw,+net_bind_service \
    --ambient-caps=+net_raw,+net_bind_service \
    -- /bin/true 2>/dev/null; then
    exec setpriv --reuid=orbishub --regid=orbishub --init-groups \
      --inh-caps=+net_raw,+net_bind_service \
      --ambient-caps=+net_raw,+net_bind_service \
      -- /usr/local/bin/orbishub "$@"
  fi
  exec setpriv --reuid=orbishub --regid=orbishub --init-groups -- /usr/local/bin/orbishub "$@"
fi
exec /usr/local/bin/orbishub "$@"
