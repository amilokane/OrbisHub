#!/bin/sh
set -eu
if [ "$(id -u)" -eq 0 ]; then
  chown -R orbishub:orbishub "${ORBISHUB_DATA_DIR:-/agent-data}" 2>/dev/null || true
  exec setpriv --reuid=orbishub --regid=orbishub --init-groups \
    --inh-caps=+net_raw,+net_bind_service \
    --ambient-caps=+net_raw,+net_bind_service \
    -- /usr/local/bin/orbishub "$@"
fi
exec /usr/local/bin/orbishub "$@"
