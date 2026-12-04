#!/bin/sh
set -eu
umask 077
rm -f /broker-approle/reader-* /broker-approle/operator-*
export VAULT_TOKEN
VAULT_TOKEN=$(od -An -N32 -tx1 /dev/urandom | tr -d ' \n')
# Dev mode prints its root token. Keep that startup output out of Docker logs.
vault server -dev -dev-root-token-id="$VAULT_TOKEN" -dev-listen-address=0.0.0.0:8200 >/tmp/vault-startup.log 2>&1 &
server=$!
trap 'kill "$server" 2>/dev/null || true; wait "$server" || true' EXIT
trap 'exit 0' TERM INT
tries=0
until vault status >/dev/null 2>&1; do
  kill -0 "$server" 2>/dev/null || { echo 'Vault exited during startup' >&2; exit 1; }
  tries=$((tries + 1))
  [ "$tries" -lt 60 ] || exit 1
  sleep 1
done
case "${VAULT_AUDIT:-true}" in
  true) vault audit enable file file_path=/vault/audit/events.jsonl ;;
  false) ;;
  *) echo 'VAULT_AUDIT must be true or false' >&2; exit 1 ;;
esac
vault secrets enable database
vault write database/config/demo \
  plugin_name=postgresql-database-plugin \
  allowed_roles=catalog,inventory \
  connection_url='postgresql://{{username}}:{{password}}@postgres:5432/broker_demo?sslmode=disable' \
  username=postgres password=local-demo-postgres

for mapping in catalog:catalog_reader inventory:inventory_reader; do
  role=${mapping%:*}
  grant=${mapping#*:}
  vault write "database/roles/$role" db_name=demo default_ttl=60s max_ttl=60s \
    creation_statements="CREATE ROLE \"{{name}}\" WITH LOGIN PASSWORD '{{password}}' VALID UNTIL '{{expiration}}'; GRANT $grant TO \"{{name}}\";" \
    revocation_statements='DROP ROLE IF EXISTS "{{name}}";'
done

vault auth enable approle
for role in reader operator; do
  {
    printf '%s\n' 'path "database/creds/catalog" { capabilities = ["read"] }'
    printf '%s\n' 'path "sys/leases/revoke/database/creds/catalog/*" { capabilities = ["update"] }'
    if [ "$role" = operator ]; then
      printf '%s\n' 'path "database/creds/inventory" { capabilities = ["read"] }'
      printf '%s\n' 'path "sys/leases/revoke/database/creds/inventory/*" { capabilities = ["update"] }'
    fi
  } | vault policy write "broker-$role" -
  vault write "auth/approle/role/broker-$role" \
    token_policies="broker-$role" token_no_default_policy=true token_type=service \
    token_ttl=5m token_max_ttl=5m secret_id_ttl=24h secret_id_num_uses=0
  vault read -field=role_id "auth/approle/role/broker-$role/role-id" > "/broker-approle/.$role-role-id"
  vault write -f -field=secret_id "auth/approle/role/broker-$role/secret-id" > "/broker-approle/.$role-secret-id"
  for field in role-id secret-id; do
    chgrp 10001 "/broker-approle/.$role-$field"
    chmod 0440 "/broker-approle/.$role-$field"
    mv "/broker-approle/.$role-$field" "/broker-approle/$role-$field"
  done
done
wait "$server"
