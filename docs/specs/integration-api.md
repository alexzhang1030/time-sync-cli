# Time Synchronization Integration API

Status: approved for implementation

## Objective

Expose time synchronization health as a stable machine contract for local
supervisors, fleet agents, deployment gates, and authenticated automation.
Package the observer as a hardened systemd service and keep privileged
configuration changes behind an explicit control-plane switch.

## Runtime and project conventions

- Go 1.22, Cobra, and the standard `net/http` stack.
- `/usr/bin/timesync` is the installed binary used by generated systemd units.
- `internal/status` remains the source of role-aware NTP/PTP health.
- `internal/readiness` owns stability timing and readiness transitions.
- `internal/api` owns HTTP, SSE, metrics, authentication, and job routing.
- `internal/control` owns serialized apply and rollback jobs.
- Repository API descriptions live in `api/openapi.json` and
  `api/asyncapi.json`.
- Public client code lives in `pkg/timesyncclient`.

## Read interface

| Method | Path | Contract |
| --- | --- | --- |
| `GET` | `/v1/status` | Cached `status.Report`; `200` or `503` |
| `GET` | `/v1/readiness` | Stable readiness snapshot; `200` ready or `503` |
| `GET` | `/v1/events` | SSE stream with snapshot, ready, and lost events |
| `GET` | `/metrics` | Prometheus text exposition |

The collector runs once per polling interval. HTTP handlers consume the cached
observation. Collector errors are sanitized at the HTTP boundary and counted in
metrics.

## Event contract

Each SSE event carries:

- `schema_version`
- `boot_id`
- `type`
- `previous_health`
- `reason`
- the readiness snapshot

Event IDs use `<boot_id>:<sequence>`, where the boot component is unique to one
API process lifetime. A new connection receives a snapshot.
A reconnect with `Last-Event-ID` receives retained transitions after that ID.
An unavailable replay range receives a current snapshot with
`reason=replay_reset`. The server retains a bounded event ring and limits
concurrent SSE clients.

## Local and remote transport

The CLI supports one TCP listener or one Unix socket:

```text
timesync api --listen 127.0.0.1:8080
timesync api --unix-socket /run/timesync/api.sock
```

The packaged service uses `/run/timesync/api.sock`, mode `0660`, and group
`timesync-api`. TCP listeners beyond loopback require `--allow-remote`.
Operational guidance places remote access behind an authenticated TLS proxy or
mutual TLS gateway.

## Metrics and logs

Prometheus metrics:

- `timesync_ready`
- `timesync_health_state{state=...}`
- `timesync_offset_seconds`
- `timesync_last_transition_timestamp_seconds`
- `timesync_status_collection_errors_total`
- `timesync_sse_clients`

Transitions and control jobs emit JSON log records with timestamps, event or job
IDs, health, reason, operation, and outcome. Authorization values and raw
collector errors stay outside logs and HTTP responses.

## Control plane

Control endpoints are registered when all of these conditions hold:

- `--enable-control`
- `--control-token-file <path>`
- a token file with owner-only permissions

Endpoints:

| Method | Path | Contract |
| --- | --- | --- |
| `POST` | `/v1/control/jobs` | Create an apply or rollback job |
| `GET` | `/v1/control/jobs/{id}` | Read a job and its plan/result |

Every request uses `Authorization: Bearer <token>`. Job creation also requires
`Idempotency-Key`. Apply jobs generate and return a plan. `dry_run` defaults to
`true`; an execution request sets `dry_run=false` and `confirm=true`. Rollback
uses the same execution confirmation. One worker serializes privileged jobs.
Job records and an append-only audit log persist under a configured state
directory. Idempotency keys resolve to the original job after restarts.

The packaged service starts in observer mode. Operators enable the control plane
through a reviewed systemd drop-in and a root-owned token file.

## Threat model

Protected assets:

- system clock integrity
- NTP/PTP and systemd configuration
- backup and rollback state
- authentication token
- host topology and health detail

Primary threats and controls:

| Threat | Control |
| --- | --- |
| Remote status disclosure | Unix socket package default; explicit remote flag; TLS gateway guidance |
| Unauthorized clock reconfiguration | opt-in control plane; bearer authentication; owner-only token |
| Replay or duplicate mutation | required idempotency key; persistent job mapping |
| Concurrent configuration writers | serialized job worker; cross-process apply/rollback/uninstall lock |
| Accidental mutation | dry-run default; explicit confirmation; plan stored with job |
| Request resource exhaustion | body/header limits; SSE client cap; bounded replay ring |
| Secret leakage | constant-time token comparison; sanitized errors; structured log field allowlist |
| Loss of forensic history | append-only JSON audit records and persisted job snapshots |

## Compatibility

- `/v1` fields remain additive within the major version.
- Existing field meaning and JSON types remain stable.
- Breaking changes require a new API major path and schema version.
- OpenAPI and AsyncAPI documents are parsed and checked in tests.
- Golden fixtures capture readiness and event payloads.

## Verification

Repository gates:

```text
go test ./...
go test -race ./internal/api ./internal/control ./internal/readiness ./internal/cmd
go vet ./...
git diff --check
```

Integration gates:

- TCP and Unix-socket smoke tests
- SSE reconnect and replay tests
- authentication, idempotency, serialization, audit, and restart tests
- systemd unit syntax and package-content checks
- OpenAPI/AsyncAPI contract checks
- clean build of the Go and Python client examples

Live fleet acceptance uses an explicitly selected host after package
installation. Each role change ends with `sudo timesync status`; PTP acceptance
also checks linuxptp tools, hardware timestamping, guard status, and relevant
journals.

## Delivery boundary

Repository implementation, local verification, package assets, and runbooks are
part of this change. Live host installation and role mutation require an exact
target host, interface, role, source, and sudo authority.
