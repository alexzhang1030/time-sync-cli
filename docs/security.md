# Integration API Security

The API has two trust levels:

- read endpoints expose time health, role, source, interface, service, and clock
  details
- control endpoints execute privileged configuration and rollback jobs

The packaged service exposes the read endpoints through a local Unix socket.
The control endpoints appear only when an operator enables them with a private
token and a root process.

The packaged control drop-in retains the observer filesystem and clock
protections, adds writable paths for managed configuration and job state, and
adds the address families required for interface inspection.

## Trust boundaries

| Boundary | Security control |
| --- | --- |
| Local read access | `/run/timesync/api.sock`, mode `0660`, `timesync-api` group |
| Remote read access | authenticated TLS gateway, source policy, request limits |
| Local control access | Unix socket plus bearer token |
| Remote control access | Unix socket or loopback API behind an authenticated TLS gateway |
| Mutation execution | root process, explicit confirmation, serialized worker |
| Duplicate requests | persistent idempotency-key mapping |
| Stored evidence | owner-only job store and append-only audit records |

Treat membership in `timesync-api` as access to host topology and synchronization
health. Review group membership through the host identity-management process.

## Control token

The token is a bearer credential with 32 to 512 printable ASCII characters.
Store it in an absolute-path, root-owned regular file with mode `0600`. The API
checks file ownership, permissions, type, and file identity while opening it.

Generate and rotate tokens with an owner-only umask:

```bash
sudo sh -c 'umask 077; openssl rand -hex 32 > /etc/timesync-cli/api.token'
sudo chown root:root /etc/timesync-cli/api.token
sudo chmod 0600 /etc/timesync-cli/api.token
sudo systemctl restart timesync-api.service
```

Distribute the token through the fleet secret-management system. Keep it out of
source control, unit files, command history, metrics, and logs. Rotate it after
operator changes, gateway exposure, host compromise, or unexpected control
activity.

The default Go clients stop at HTTP redirects. A caller-provided HTTP client
should apply the same policy before carrying a control token.

## Remote gateway requirements

The control process accepts Unix sockets and loopback TCP. A remote gateway
should provide:

- TLS 1.2 or newer with managed certificates
- client authentication through mTLS or an identity-aware proxy
- authorization scoped to named operators and automation identities
- source-network policy
- request body, header, concurrency, and rate limits
- SSE streaming and `Last-Event-ID` forwarding
- access logs with subject, route, response code, and request ID
- bearer-header redaction

Use separate gateway policy for read and control routes. Control routes require
the narrower operator identity set.

## Mutation safeguards

Control requests use a durable asynchronous job:

1. Request validation accepts known fields and bounded values.
2. Dry-run is the default.
3. Execution requires `dry_run=false` and `confirm=true`.
4. Each request requires a validated idempotency key.
5. One worker serializes apply and rollback.
6. A cross-process lock serializes CLI, TUI, and API configuration writes.
7. PTP execution validates hardware timestamping.
8. The existing planner, backup, executor, and rollback path perform the change.
9. A status report records post-execution validation.

Automation should review the dry-run plan, compare it with policy, execute with a
new idempotency key, poll the terminal state, and run the live-host acceptance
gate.

## Resource limits

The server applies:

- 16 KiB maximum control request bodies
- 16 KiB maximum HTTP headers
- bounded status response reads in the clients
- bounded SSE replay history
- bounded concurrent SSE clients
- bounded queued and retained control jobs
- timeouts for header reads, idle connections, and shutdown
- a request read timeout for bounded control bodies

The remote gateway supplies per-identity rate and connection limits.

## Logs and audit

Readiness transitions and job lifecycle changes use structured JSON logs.
Control audit entries contain hashes of the idempotency key and request. HTTP
errors expose stable error codes and sanitized messages.

Forward service journals and `/var/lib/timesync-api/audit.jsonl` to a
host-independent logging system. Remote retention gives incident responders a
durable evidence source after host-level compromise.

Audit review should correlate:

- gateway identity and request ID
- API job ID
- idempotency and request hashes
- operation, role, dry-run flag, and job state
- package version and binary checksum
- post-execution status and live acceptance output

## Review triggers

Run a security review for changes to:

- `/v1` schemas or authentication behavior
- listener and proxy topology
- systemd sandbox settings
- token loading or comparison
- request validation
- planner, apply, backup, or rollback behavior
- job persistence, audit records, or recovery
- log fields carrying host or request data

The review includes unauthorized requests, malformed bodies, oversized bodies,
idempotency conflicts, queue saturation, restart recovery, log redaction, and
live rollback evidence.
