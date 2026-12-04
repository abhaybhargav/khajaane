#!/bin/sh
set -eu

if [ "${1:-}" = audit ]; then
  exec broker "$@"
fi

case "${BROKER_AUDIT:-true}" in
  true) config=/etc/broker/config.json ;;
  false)
    config=$(mktemp)
    sed '1a\  "DisableAudit": true,' /etc/broker/config.json > "$config"
    ;;
  *) echo 'BROKER_AUDIT must be true or false' >&2; exit 1 ;;
esac
rm -f /sockets/reader/broker.sock /sockets/operator/broker.sock
exec broker serve "$config"
