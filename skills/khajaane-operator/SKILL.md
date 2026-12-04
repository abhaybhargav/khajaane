---
name: khajaane-operator
description: Configure or diagnose Khajaane for an authorized operator. Load when setting up an agent socket and role, a Vault AppRole policy, an upstream operation, or broker and Vault auditing.
---

# Operate Khajaane

Use the [Khajaane guide](https://abhaybhargav.github.io/khajaane/) for installation, Compose, and deployment commands. Establish which environment, socket role, upstream action, and audit behavior the operator requested. Inspect existing configuration and policies before modifying them. Preserve existing role boundaries.

1. Define a named operation with a fixed upstream. For PostgreSQL, use parameterized, fixed read-only SQL and a bounded row count. For HTTP, expose only permitted response fields and restrict the upstream credential's scope.
2. Add the operation only to the intended socket role. Assign a separate AppRole and Vault policy to each broker role. Give KV operations read access to the exact KV field's path and database operations read access to the exact issuance path plus update access to its matching lease-revocation path. Disable the default policy. Provision AppRole ID files through the operator's secret system and keep them outside the harness.
3. Give the harness access only to its assigned socket. Supply the permitted aliases and request inputs to the agent. Configure MCP using `khajaane mcp /absolute/path/to/agent.sock`, or supply the CLI and socket to a shell-capable agent.
4. Verify one allowed call and one disallowed call through the real role socket. For PostgreSQL, check the lease issuance and revocation events in Vault. With audits enabled, correlate the broker's Vault request ID to the issuance event. For mutations, use a safe test environment or an explicitly authorized call.
5. Keep the dashboard operator-only. Use its recent events or the broker audit command to correlate with Vault audit events, and treat a revocation failure as outstanding until verified or expired.

Use an operator identity to provision policies. Keep credentials and AppRole files out of the conversation and publishable artifacts. Report outcomes and metadata with any sensitive values omitted.
