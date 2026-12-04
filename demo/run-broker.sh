#!/bin/sh
set -eu

if [ "${1:-}" = audit ]; then
  exec broker "$@"
fi

umask 077
if [ ! -s /state/admin-password.hash ]; then
  if [ ! -s /state/admin-password ]; then
    od -An -N24 -tx1 /dev/urandom | tr -d ' \n' > /state/admin-password.tmp
    mv /state/admin-password.tmp /state/admin-password
  fi
  broker password-hash < /state/admin-password > /state/admin-password.hash.tmp
  mv /state/admin-password.hash.tmp /state/admin-password.hash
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
