# ADR 0001: Integration API boundaries

- Status: Accepted
- Date: 2026-07-30

## Context

External supervisors, deployment systems, fleet agents, and monitoring systems
need a stable completion signal. Some operators also need remote role changes
with durable results and audit evidence. Time synchronization changes affect the
system clock, NTP/PTP services, host configuration, and rollback state.

## Decision

The integration surface has four layers:

1. `timesync wait-ready` provides a one-time local process gate.
2. A cached read API provides status and stable readiness.
3. SSE publishes server-instance-scoped, replayable readiness transitions.
4. An opt-in authenticated job API serializes apply and rollback operations.

The packaged service runs the observer over
`/run/timesync/api.sock`, mode `0660`, group `timesync-api`. Remote readers use
an authenticated TLS gateway, mutual-TLS gateway, SSH tunnel, or equivalent
protected transport.

The control plane requires:

- an explicit `--enable-control` flag
- a root process
- an owner-only bearer token
- a Unix socket or loopback TCP listener
- a unique idempotency key for each request body
- dry-run as the request default
- explicit confirmation for execution
- one serialized worker
- a cross-process apply/rollback/uninstall lock shared with CLI and TUI
- durable job records and append-only audit records
- post-execution status collection

OpenAPI and AsyncAPI files define the public contracts. `/v1` evolves through
additive fields. Breaking changes receive a new major path.

## Rationale

Cached observation gives every consumer the same health sample and bounds the
cost of status collection. Unix socket permissions provide a direct local
authorization boundary. SSE supplies ordered changes and reconnect semantics
with a compact protocol. Durable jobs give callers stable idempotency,
supervision, and forensic records across process restarts.

Apply and rollback share the existing planner, hardware validation, backup,
executor, and status collector. This keeps role and clock-writer behavior
consistent across CLI, TUI, and API entry points.

## Consequences

- Integrators consume stable schemas and opaque event cursors.
- Operators manage socket-group membership and remote gateway policy.
- Control deployments carry an explicit systemd override with the required
  write and address-family permissions.
- Every executed job has a prior plan, a durable lifecycle, and audit evidence.
- Live fleet acceptance remains tied to an exact host, interface, role, source,
  package artifact, and operator.

## Alternatives considered

### File-based completion marker

A marker offers a local latch. It carries limited health detail, replay, and
multi-consumer semantics.

### Per-client status polling

Independent polling increases subprocess load and allows consumers to observe
different samples.

### Webhook delivery

Webhook delivery adds endpoint discovery, retry storage, outbound network
policy, and receiver authentication. SSE keeps connection ownership with the
consumer and supports cursor replay.

### Synchronous mutation requests

Long-running synchronous requests couple HTTP lifetime to systemd operations.
Durable jobs give callers independent polling, idempotency, restart recovery,
and audit history.
