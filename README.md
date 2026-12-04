# Khajaane

[Read the published guide](https://abhaybhargav.github.io/khajaane/)

Khajaane means “treasury” in Kannada. It is a Vault-backed credential broker for AI agents. An agent supplies an operation name and an optional JSON object. The Go daemon resolves the name against its role policy. For HTTP, it reads a Vault KV v2 field and authenticates the configured upstream request. For PostgreSQL, it obtains a short-lived login from the Vault database secrets engine and runs the configured query. The agent receives the permitted result. The Unix socket API and the stdio MCP adapter use the same policy.

## Install the agent skills and CLI

The [Khajaane skill](https://github.com/abhaybhargav/khajaane/tree/main/skills/khajaane) teaches agents to use an assigned socket or MCP tool without handling credentials. The [operator skill](https://github.com/abhaybhargav/khajaane/tree/main/skills/khajaane-operator) covers provisioning, role policies, and verification. Install the operator skill only in a harness used by an authorized operator.

For Codex, use the project’s `.agents/skills/` directory. For Claude Code, use `.claude/skills/`. Copy the desired skill folder with its `SKILL.md` into that directory. To install the call skill from a clone of this repository into your current project:

```sh
git clone https://github.com/abhaybhargav/khajaane.git /tmp/khajaane-skills
mkdir -p .agents/skills                 # Use .claude/skills for Claude Code
cp -R /tmp/khajaane-skills/skills/khajaane .agents/skills/
# Add khajaane-operator only to an operator's harness.
```

Download the platform archive and checksum list from [GitHub Releases](https://github.com/abhaybhargav/khajaane/releases/latest). Archive names use `linux` or `darwin` with `amd64` for x86-64 and `arm64` for ARM64. Verify the archive before extracting it. For example, on Linux x86-64, set the version to match the archive you downloaded:

```sh
version=0.2.0
archive="khajaane_${version}_linux_amd64.tar.gz"
awk -v archive="$archive" '$2 == archive' SHA256SUMS | sha256sum -c -
tar -xzf "$archive"
install -d "$HOME/.local/bin"
install -m 0755 khajaane "$HOME/.local/bin/khajaane"
"$HOME/.local/bin/khajaane" --version
```

On macOS, use `shasum -a 256 -c -` in place of `sha256sum -c -`. Add the install directory to your PATH or configure your harness with the absolute executable path. The skill needs either a configured MCP server or both the CLI and an assigned broker socket. Skills supply operating instructions and the broker enforces access.

Use the same executable for MCP or shell calls:

```sh
khajaane mcp /absolute/path/to/agent.sock
khajaane call /absolute/path/to/agent.sock list-catalog
printf '%s' '{"sku":"A-100"}' | khajaane call /absolute/path/to/agent.sock find-item -
```

## Maintainer releases

Push a stable version tag such as `v0.1.1` to publish GitHub Release downloads. The [release workflow](https://github.com/abhaybhargav/khajaane/actions/workflows/release.yml) tests the source, builds Linux and macOS binaries for x86-64 and ARM64, verifies the archives and CLI version, and publishes the binaries, skill bundle, and SHA-256 checksums. The tag supplies the version printed by the release executable. A manual workflow run builds downloadable Actions artifacts without publishing a release.

## Run the Compose demo

From this directory, run:

```sh
docker compose --profile harness build
docker compose up -d --wait
```

Compose starts Postgres, provisions two Vault database roles and broker policies, and starts the Go daemon. If your Docker builder needs a custom CA for Go or npm downloads, the Dockerfile accepts a BuildKit secret named `build_ca` containing the trusted PEM bundle. To verify the reader socket without model access:

```sh
docker compose run --rm --entrypoint broker claude call /sockets/reader/broker.sock list-catalog
docker compose run --rm --entrypoint broker claude call /sockets/reader/broker.sock list-inventory
docker compose run --rm --entrypoint broker claude-operator call /sockets/operator/broker.sock list-inventory
```

The Compose demo also starts the operator dashboard. Follow the [dashboard walkthrough](#use-the-operator-dashboard) to sign in and inspect these calls.

The catalog call and operator inventory call return sample rows. The reader inventory call returns `operation not permitted` and exits nonzero. Run the harness with `ANTHROPIC_API_KEY` set in the host environment, or sign in interactively in Claude Code:

```sh
docker compose run --rm claude
```

Ask Claude to call `broker_call` with operation `list-catalog`. To try a parameterized query, use operation `find-item` with body `{"sku":"A-100"}`. Run `docker compose run --rm claude-operator` to use the operator socket. Claude's model-provider authentication is separate from the credentials brokered for database calls.

The demo uses an ephemeral Vault dev server, a known local Postgres bootstrap password, and plaintext service traffic on an internal Docker network. Only the read-only operator dashboard publishes a port, bound to host loopback by default. Both harness containers are on a separate network and each mounts only its own socket volume. Production deployment requires a persistent Vault server, narrowly scoped DB provisioning accounts, TLS to Vault and Postgres, and securely rotated AppRole SecretIDs.

### Inspect audit events

Both trails are enabled in the demo. The broker records role, operation, outcome, timestamps and Vault issue/read request ID in bbolt. The Vault file device records authentication, issuance, and revocation events with its default HMAC redaction. Match the broker's `VaultRequestID` with the Vault event's `request.id`.

```sh
docker compose exec -T vault cat /vault/audit/events.jsonl
docker compose stop broker
docker compose run --rm --no-deps broker audit /state/audit.db
docker compose start broker
```

Set `BROKER_AUDIT=false` or `VAULT_AUDIT=false` independently before `docker compose up -d --wait` to turn off the corresponding trail. Existing audit data persists in its volume. `docker compose down` stops and removes the containers while keeping the audit and database volumes.

## Use the operator dashboard

### Open the console and sign in

- **Local Compose:** If Docker is running on the same machine as your browser, open [http://localhost:3000](http://localhost:3000).
- **Codex Cloud:** Open the workspace's authenticated HTTP preview for port `3000` while signed in to Codex. The Cloud machine's loopback address is local to that machine. For a new Compose preview, set `DashboardAuth.Origin` in `demo/broker.json` to the exact HTTPS preview origin without a trailing slash. Run `DASHBOARD_BIND=0.0.0.0 docker compose up -d --build --wait broker` on the Cloud machine to rebuild the broker and publish port `3000` there. Keep the demo behind the authenticated preview.
- **Your own deployment:** Open the HTTPS URL configured as `DashboardAuth.Origin`. The reverse proxy must preserve the original Host header.

In Compose, sign in as `admin`. The broker generates a unique password on first boot and stores it in the private state volume. Run this from a trusted terminal on the machine running Compose:

```sh
docker compose exec -T broker cat /state/admin-password
```

If your deployment has OIDC configured, choose **Continue with SSO** and sign in with an approved identity. See [authentication setup](#authenticate-to-the-dashboard-and-http-api) for local admin provisioning and SSO configuration.

### Review roles and recent calls

1. In **Overview**, check the role and operation counts and whether broker audit recording is enabled. Choose **Refresh data** after running new calls.
2. In **Role access**, review the operation aliases available to each role. In the demo, both roles can call `list-catalog` and `find-item`. The `operator` role can also call `list-inventory`. Agents get their permissions from the Unix socket assigned to them.
3. In **Audit trail**, select a **Role** to filter the latest 100 broker events. Each row shows the time, role, operation, outcome, and Vault request ID if one was recorded. Match that ID to `request.id` in Vault's audit log. A call denied by the broker may have no Vault request ID.

The console is read-only. Edit the broker configuration to change policies. Use **Appearance** to select System, Light, or Dark, and choose **Sign out** to end your session.

## Build and configure

```sh
go build -o broker .
```

Go 1.26 and a Unix filesystem socket are required. [The GitHub configuration](examples/github.json) maps `github-user` to `GET https://api.github.com/user`. Store the upstream credential in the Vault KV v2 field `token` at `secret/github`, using your existing secret provisioning process. Provision a Vault AppRole with the [example read policy](examples/github.hcl), a short service token lifetime, and the default policy disabled. Store the RoleID and SecretID in the two files specified by `VaultAppRole`. The broker logs in with AppRole, caches its service token in memory, and rereads the ID files before each new login. It does not accept a pre-issued Vault token. Set `VaultNamespace` if required, or `Mount` in `VaultAppRole` for a nondefault AppRole mount.

Run `broker serve /absolute/path/to/config.json` under a dedicated daemon account. Create the socket and audit directories first. The daemon account needs write access to both directories and read access to the AppRole ID files. Give the agent account execute access to a broker-owned socket directory and set `SocketGroup` in the configuration to the numeric GID of a dedicated client group. The broker sets the socket to mode `0660` in that group. With `SocketGroup` omitted, the socket is owner-only. The daemon must be permitted to assign the configured group. Keep the configuration, audit database, AppRole ID files, daemon process, and executable under operator control. The agent must run as a different OS user in deployments where the agent can execute arbitrary code. To configure multiple roles in one daemon, replace the top-level socket settings with a `Roles` map. Each role specifies its `Socket`, optional `SocketGroup`, and `Operations` allowlist. Configure a separate `VaultAppRole` and least-privilege Vault policy for each role. A single-role broker can put that AppRole at the top level. Use distinct OS groups and give each agent access to only its assigned socket. The broker derives the role from the socket, so callers cannot select their role in the request. The [Compose policy](demo/broker.json) demonstrates the reader and operator roles.

### AppRole privileges and rotation

A broker service token should have only the KV reads or database role issuance paths that its socket role needs, plus targeted lease revocation paths for dynamic credentials. Omit the default policy and grant no provisioning, policy management, or broad lease management capabilities. [The demo bootstrap](demo/bootstrap-vault.sh) defines scoped reader and operator policies. Provision AppRoles and deliver their IDs outside the broker using a separate privileged workflow. Keep ID files accessible only to the daemon and the provisioning process. Use atomic file replacement when rotating SecretIDs. Configure a token lifetime of at least 45 seconds to cover the operation and lease cleanup. The demo uses five-minute service tokens and reusable SecretIDs that expire after 24 hours. In deployments with bounded SecretID use counts, replenish the SecretID before the broker next logs in.

Set `DashboardAddress` and `DashboardAuth` to enable the operator console. Leave `DashboardAddress` unset to disable it. The dashboard shows role names, operation aliases, and broker audit metadata. The dashboard and its HTTP API use the same session.

TLS verification uses the host trust store. `AllowLoopbackHTTP` enables plaintext only for numeric loopback addresses and is intended for local development.

## Authenticate to the dashboard and HTTP API

Khajaane supports one local super-admin account and optional OIDC single sign-on. Both methods grant operator access to the current read-only dashboard and audit API. Agent access stays on role-scoped Unix sockets and uses neither dashboard login method.

### Bootstrap the local super admin

Choose a strong password between 12 and 72 bytes. Pass it on stdin to `khajaane password-hash`, and store the resulting bcrypt hash in a daemon-readable file. In Bash, for example:

```sh
umask 077
read -rsp 'Dashboard admin password: ' password
printf '\n'
printf '%s' "$password" | khajaane password-hash > admin-password.hash
unset password
```

Move the hash into place with your deployment tool. Give the broker account read access, and keep the file outside agent mounts. Configure the following fields in the broker JSON:

```json
{
  "DashboardAddress": "127.0.0.1:3000",
  "DashboardAuth": {
    "Origin": "https://khajaane.example.com",
    "AdminUsername": "admin",
    "AdminPasswordHashFile": "/etc/khajaane/secrets/admin-password.hash"
  }
}
```

Use the browser-facing origin with no trailing slash. For local HTTP, use the exact loopback URL, such as `http://localhost:3000`. For a remote console, terminate TLS at a reverse proxy and preserve the original Host header. Existing configurations that enabled a dashboard must add `DashboardAuth` before starting the new version. `Origin` replaces the old `DashboardHost` setting.

To rotate the local password, generate a new hash, replace the hash file atomically, and restart the broker. The broker reads the hash on startup. Restarting also clears active sessions. The Compose-only plaintext demo password can be removed from the private state volume after retrieval. A fresh production deployment needs only the hash file.

### Enable OIDC single sign-on

Register a confidential web client with your identity provider. Enable Authorization Code flow with PKCE S256 and set its callback URL to `https://khajaane.example.com/auth/oidc/callback`. Store the client secret in a daemon-readable file. Add an `OIDC` object inside `DashboardAuth`:

```json
"OIDC": {
  "Issuer": "https://identity.example.com/realms/engineering",
  "ClientID": "khajaane",
  "ClientSecretFile": "/etc/khajaane/secrets/oidc-client-secret",
  "AllowedSubjects": ["operator-subject-id"]
}
```

Use the provider's exact issuer URL and each approved user's immutable `sub` claim for this client. Email addresses are not used for authorization. The operator signs in using **Continue with SSO**. Khajaane checks the ID token and the allowlist before creating a local session. The local admin remains available during IdP outages. Restart the broker after changing the allowlist or client secret to apply the change and invalidate active sessions.

### Call the dashboard API

`GET /api/overview` requires the same session cookie as the web console and returns HTTP `401` without a valid session. Browser callers can use same-origin requests after either sign-in method. Scripted callers can sign in as the local admin with `POST /auth/login` using a URL-encoded `username` and `password`, the exact configured `Origin` header, and a private cookie jar. Send the resulting cookie with subsequent requests. Keep it out of logs and agent contexts. It grants operator access until logout, expiry after eight hours, or broker restart. Khajaane sign-out ends its own session while the identity provider retains its session.

## Call through MCP

The executable and socket path below are local to the harness. MCP runs as the agent account and forwards requests to the socket.

**Claude Code**

```sh
claude mcp add --transport stdio khajaane -- \
  /opt/khajaane/broker mcp /run/khajaane/agent.sock
```

**Codex**

```toml
[mcp_servers.khajaane]
command = "/opt/khajaane/broker"
args = ["mcp", "/run/khajaane/agent.sock"]
```

Call the MCP tool `broker_call` with `{"operation":"github-user"}`. Give the agent the aliases it is expected to use and the allowed request inputs.

**OpenAI Agents SDK**

```python
from agents import Agent, Runner
from agents.mcp import MCPServerStdio

async def run():
    async with MCPServerStdio(
        params={
            "command": "/opt/khajaane/broker",
            "args": ["mcp", "/run/khajaane/agent.sock"],
        },
        client_session_timeout_seconds=40,
    ) as server:
        agent = Agent(
            name="GitHub assistant",
            instructions="Use broker_call with operation github-user to read the profile.",
            mcp_servers=[server],
        )
        return await Runner.run(agent, "What is my GitHub login?")
```

**LangChain**

Import `github_tool` from [the example adapter](examples/langchain_tool.py) and pass `github_tool("/run/khajaane/agent.sock")` in the agent's tools list. It requires `httpx` and `langchain-core`. You can also connect an MCP-enabled LangChain client to the same stdio command. Each framework's model-provider authentication is configured independently from the upstream credentials managed here.

## Call from any harness with shell or Unix socket access

```sh
/opt/khajaane/broker call /run/khajaane/agent.sock github-user

curl --unix-socket /run/khajaane/agent.sock \
  http://broker/v1/call -H 'Content-Type: application/json' \
  -d '{"operation":"github-user"}'
```

Non-GET operations can accept a JSON object in `body`. For HTTP operations, the upstream URL, HTTP method, authentication header, optional fixed query string, and output fields all come from configuration. Successful calls return `{"status":200,"data":{"login":"example"}}`. Failures return an `error` and, where available, the upstream `status`. The CLI exits nonzero on failure.

## Dynamic PostgreSQL credentials

A PostgreSQL operation uses a Vault database secrets engine path such as `database/creds/catalog` in `VaultPath` and a `Postgres` block with a credential-free `DSN`, fixed `SQL`, optional ordered `Parameters`, and `MaxRows`. The agent supplies only the operation name and named string parameters. The broker binds those parameters to SQL placeholders and opens a dedicated connection with fresh leased credentials and runs a read-only transaction. Database fields are returned as strings or nulls.

The broker closes the connection and asks Vault to revoke the lease after each call, including failed queries. If revocation fails, the caller receives a generic error and the audit outcome is `revoke_failed`. Configure a short Vault TTL and database-side password expiration so the credentials also expire after a broker crash or interrupted revocation. This demo uses 60-second Vault leases. Vault adds a five-second buffer to PostgreSQL `VALID UNTIL`. The broker does not persist the leased credentials or lease ID. The Vault runtime policy needs read access to the credentials path and update access to the matching `sys/leases/revoke/<mount>/creds/<role>/*` path.

PostgreSQL TLS uses `sslmode=verify-full` with a trusted CA. Use `PGSSLROOTCERT` to specify a PostgreSQL CA file for the daemon. Keep `AllowInsecureDemo` disabled outside the isolated demo. PostgreSQL support covers fixed read-only operations. Add a separate connector to support other database engines or operations.

## Policy and state

- The daemon accepts up to 32 calls in flight. It uses bounded HTTP requests, connection pooling, separate Vault and upstream clients, and no redirect following. Inbound headers and query parameters cannot be used to control upstream requests.
- Successful response bodies are exposed through configured top-level field names. An empty list returns only the status. A match for the literal credential within a selected field's name or nested decoded JSON blocks the response. Upstream headers and error bodies stay inside the broker.
- Configure only trusted upstream operations and narrowly scoped upstream credentials. An allowed field can contain nested data, and a cooperating upstream can transform or split a credential before returning it. Choose fields for which the upstream guarantees safe contents. Treat request bodies as agent-controlled input when reviewing which operations to expose.
- By default, the bbolt file retains the latest 10,000 recorded attempts with IDs, roles, operation names, timestamps, outcomes, and Vault request IDs where available. Set `DisableAudit` in the broker configuration to disable this trail. A pending entry can indicate an interrupted call. Stop the daemon and run `broker audit /absolute/path/to/audit.db` as the operator to read newline-delimited JSON. A failed response can follow a completed upstream side effect, so review mutation calls before retrying.
- Existing SDKs that require a provider-specific URL, arbitrary paths, native database access, or streaming responses need a protocol adapter or a broker tool wrapper.

Run `go test -race ./...` to test concurrent calls, audit persistence, credential rotation, redirect rejection, and response filtering.

## Understand the trust boundary

A call travels from the harness to its Unix socket, through the broker's role allowlist, and then to the configured upstream. A role comes from the socket that accepted the connection. Agents supply an operation alias and any allowed inputs. They cannot choose an upstream URL, forward arbitrary authentication headers, or select a Vault role.

The broker reads its AppRole IDs from daemon-owned files and uses the resulting Vault session internally. An HTTP operation reads one configured KV v2 field. A PostgreSQL operation requests a new leased database identity, opens a dedicated read-only transaction with bound parameters, and closes the connection before revoking the lease. On PostgreSQL, both the Vault lease lifetime and database-side password expiration matter if the broker crashes before cleanup.

The dashboard runs on a separate loopback HTTP listener and shows operation aliases, roles, and audit metadata. Keep this listener reachable only by operators. Agents should have access to their socket volume alone. The demo's ephemeral Vault, private plaintext service network, and known database bootstrap password are for local evaluation.

## Provision a production AppRole

Run these commands using a Vault provisioning identity with permission to manage policies and AppRoles. Enable the `approle` mount once if it is absent. Use separate policy names and AppRoles for each socket role.

```sh
vault policy write broker-github examples/github.hcl
vault write auth/approle/role/broker-github \
  token_policies=broker-github token_no_default_policy=true token_type=service \
  token_ttl=5m token_max_ttl=5m secret_id_ttl=24h
```

Deliver the RoleID from `auth/approle/role/broker-github/role-id` and a newly issued SecretID from `auth/approle/role/broker-github/secret-id` to daemon-owned files through your secret provisioning system. Configure their absolute paths as `RoleIDFile` and `SecretIDFile`. The latter is a sensitive credential. Replace it atomically when rotating, and make the replacement available before the existing ID or its use count expires. The daemon does not need permission to read AppRole definitions, mint SecretIDs, manage mounts, or change policies.

For PostgreSQL, configure a Vault database secrets engine connection using a database provisioning identity. Grant generated logins only the schema and table permissions needed by their operation. Give the broker policy read access to the specific issuance path and update access to the matching revocation path. For example:

```hcl
path "database/creds/catalog" {
  capabilities = ["read"]
}

path "sys/leases/revoke/database/creds/catalog/*" {
  capabilities = ["update"]
}
```

Use TLS verification on Vault and PostgreSQL, isolate broker and agent OS accounts, and keep audit state and AppRole files out of the harness. Expose a remote dashboard through an HTTPS reverse proxy and preserve the original Host header. Enable Vault audit separately on the Vault cluster and route operator audit access through your existing controls.

## Troubleshooting

| Symptom | What to check |
| --- | --- |
| `operation not permitted` | The harness is using the expected socket and the operation appears in that role's allowlist. In the demo, only the operator can call `list-inventory`. |
| `credential unavailable` | The daemon can reach Vault, its AppRole files are readable, and the active SecretID can log in. Confirm the role's scoped policy covers the KV or database issuance path. |
| `database operation failed` | Check the PostgreSQL endpoint, CA trust, database role grants, and the configured SQL and parameter names. The broker returns a generic error to protect credentials and connection details. |
| `database lease cleanup failed` | Look for the `revoke_failed` audit outcome, inspect Vault's revoke event, and check the broker's targeted lease policy and Vault's database connectivity. Treat the lease as outstanding until revoked or expired. |
| Dashboard unavailable | Check that `DashboardAddress` is enabled and that the browser uses the exact configured `DashboardAuth.Origin`. In Compose, check `docker compose ps` and `docker compose logs broker vault`. |

Use `docker compose down` to stop the local stack while retaining named volumes. With the stack running, verify the broker independently of your model provider using the CLI examples above. To check a source change, run `go test -race ./...` and `go vet ./...`.
