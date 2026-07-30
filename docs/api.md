# Integration API

The v1 API exposes cached time synchronization status, stable readiness,
replayable transition events, Prometheus metrics, and an opt-in control plane.
The packaged observer listens on `/run/timesync/api.sock`.

Machine-readable contracts:

- [OpenAPI 3.1](../api/openapi.json): HTTP paths, payloads, and errors
- [AsyncAPI 3.0](../api/asyncapi.json): SSE channel and replay metadata

## Start and connect

The distribution package installs a hardened observer service:

```bash
sudo systemctl enable --now timesync-api.service
curl --unix-socket /run/timesync/api.sock \
  http://localhost/v1/status
```

Members of the `timesync-api` group can access the packaged socket:

```bash
sudo usermod -aG timesync-api <service-user>
```

A new login session activates supplemental group membership.

For development, use loopback TCP:

```bash
sudo timesync api --listen 127.0.0.1:8080
curl http://127.0.0.1:8080/v1/status
```

The server accepts one listener. `--unix-socket` selects Unix transport and
`--listen` selects TCP transport. A TCP address beyond loopback also requires
`--allow-remote`. Remote deployments place the listener behind an authenticated
TLS or mutual-TLS gateway.

## Compatibility

| Contract | Current schema | Compatibility rule |
| --- | --- | --- |
| Status report | `1.2` | additive fields within the schema |
| Readiness snapshot and events | `1.1` | additive fields within `/v1` |
| Control jobs and durable store | `1.0` | additive fields within `/v1` |

Consumers should accept unknown JSON fields. A breaking HTTP contract receives a
new major path such as `/v2`. Event IDs are opaque cursors.

## Read endpoints

### `GET /v1/status`

Returns the cached role-aware status report.

| HTTP status | Meaning |
| --- | --- |
| `200` | A current status report is available |
| `503` | Initial collection is pending or the latest collection failed |

```bash
curl --unix-socket /run/timesync/api.sock \
  http://localhost/v1/status | jq .
```

### `GET /v1/readiness`

Returns the latest stable readiness snapshot. HTTP status is the deployment
gate; the JSON body provides the current health details.

| HTTP status | Meaning |
| --- | --- |
| `200` | Role-aware health remained healthy for `stable_for` |
| `503` | Synchronization is converging, degraded, unhealthy, unmanaged, or unavailable |

```bash
curl --unix-socket /run/timesync/api.sock \
  --include http://localhost/v1/readiness
```

Representative payload:

```json
{
  "schema_version": "1.1",
  "observed_at": "2026-07-30T08:30:00Z",
  "ready": true,
  "health": "healthy",
  "stable_for": "5s",
  "status": {
    "schema_version": "1.2",
    "role": "client",
    "healthy": true
  }
}
```

### `GET /v1/events`

Streams Server-Sent Events named `snapshot`, `ready`, and `lost`.

```bash
curl --no-buffer --unix-socket /run/timesync/api.sock \
  http://localhost/v1/events
```

Each event contains:

- `schema_version`, currently `1.1`
- `boot_id`
- `type`
- `previous_health`
- `reason`
- the full readiness snapshot

Event IDs use `<boot_id>:<sequence>`. The boot component identifies one API
process lifetime and changes after host or service restart. Persist the latest
ID after processing an event, then send it through `Last-Event-ID` after
reconnecting:

```bash
curl --no-buffer --unix-socket /run/timesync/api.sock \
  -H 'Last-Event-ID: <boot-id>:<sequence>' \
  http://localhost/v1/events
```

The server replays retained transitions and follows them with a current
`snapshot`. A cursor from another server boot receives a snapshot with
`reason=boot_changed`. An expired or future cursor receives a snapshot with
`reason=replay_reset`. An invalid cursor receives a snapshot with
`reason=invalid_last_event_id`.

The default replay ring holds 256 transitions. `--event-replay-capacity`,
`--max-event-clients`, and `--event-heartbeat` tune event delivery. Clients
should reconnect with bounded exponential backoff and reuse the last processed
event ID.

### `GET /metrics`

Returns Prometheus text exposition:

| Metric | Type | Meaning |
| --- | --- | --- |
| `timesync_ready` | gauge | Stable readiness as `0` or `1` |
| `timesync_health_state{state=...}` | gauge | One-hot overall health |
| `timesync_offset_seconds{source=...}` | gauge | Best available signed offset |
| `timesync_last_transition_timestamp_seconds` | gauge | Latest readiness transition time |
| `timesync_status_collection_errors_total` | counter | Failed status collections |
| `timesync_sse_clients` | gauge | Current event-stream clients |

```bash
curl --unix-socket /run/timesync/api.sock \
  http://localhost/metrics
```

Recommended alerts cover sustained `timesync_ready == 0`, increases in
`timesync_status_collection_errors_total`, and role-specific offset limits.

## Local completion hooks

Processes that need a one-time gate can call the CLI directly:

```bash
sudo timesync wait-ready --timeout 2m --stable-for 5s --output json
```

Exit status `0` signals stable readiness. Supervisors that need continuous
state use `/v1/events` or `/metrics`. JSON mode writes the last observed
snapshot on timeout and keeps the nonzero exit status.

## Control jobs

The control plane is an operator-enabled root service. Every request uses a
bearer token. Job creation also uses an `Idempotency-Key` containing 8 to 128
characters from `A-Z`, `a-z`, `0-9`, `_`, `.`, `:`, and `-`.

The service stores jobs in `/var/lib/timesync-api/jobs.json` and appends audit
records to `/var/lib/timesync-api/audit.jsonl`. One worker serializes apply and
rollback operations. An omitted `dry_run` field resolves to `true`. Execution
requires both `"dry_run": false` and `"confirm": true`.

Enablement and token rotation procedures live in [the operations
runbook](runbook.md).

### Dry-run an apply

Use a distinct idempotency key for each distinct request body:

```bash
TOKEN="$(sudo cat /etc/timesync-cli/api.token)"
RESPONSE="$(
  curl --silent --show-error --unix-socket /run/timesync/api.sock \
    -H "Authorization: Bearer ${TOKEN}" \
    -H 'Content-Type: application/json' \
    -H 'Idempotency-Key: slave-a-plan-20260730-001' \
    --data '{
      "operation": "apply",
      "apply": {
        "role": "client",
        "iface": "<slave-a-iface>",
        "source": "<master-ip>",
        "ptp": true
      }
    }' \
    http://localhost/v1/control/jobs
)"
printf '%s\n' "${RESPONSE}" | jq .
JOB_ID="$(printf '%s\n' "${RESPONSE}" | jq -r '.job.id')"
```

Poll the durable job:

```bash
curl --silent --show-error --unix-socket /run/timesync/api.sock \
  -H "Authorization: Bearer ${TOKEN}" \
  "http://localhost/v1/control/jobs/${JOB_ID}" | jq .
```

Terminal states are `succeeded` and `failed`. The dry-run result includes the
rendered plan and any validation error.

Control response codes:

| HTTP status | Meaning |
| --- | --- |
| `202` | A new job was persisted and queued |
| `200` | The idempotency key resolved to the original job |
| `400` | Request fields, values, confirmation, or idempotency key failed validation |
| `401` | Bearer authentication failed |
| `404` | The job ID is unknown |
| `409` | The idempotency key already belongs to another request body |
| `413` | The request body exceeds 16 KiB |
| `415` | `Content-Type` differs from `application/json` |
| `500` | Durable persistence or audit creation failed |
| `503` | The queue, retained-job store, or control service reached capacity |

Errors use a stable envelope:

```json
{
  "error": {
    "code": "INVALID_REQUEST",
    "message": "request validation detail"
  }
}
```

### Execute an apply

Review the dry-run plan, then submit the confirmed operation with a new
idempotency key:

```bash
curl --silent --show-error --unix-socket /run/timesync/api.sock \
  -H "Authorization: Bearer ${TOKEN}" \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: slave-a-apply-20260730-001' \
  --data '{
    "operation": "apply",
    "dry_run": false,
    "confirm": true,
    "apply": {
      "role": "client",
      "iface": "<slave-a-iface>",
      "source": "<master-ip>",
      "ptp": true
    }
  }' \
  http://localhost/v1/control/jobs | jq .
```

A successful execution result includes a post-apply status report. Run
`sudo timesync status` on the target as the live acceptance gate.

### Dry-run and execute rollback

```bash
curl --silent --show-error --unix-socket /run/timesync/api.sock \
  -H "Authorization: Bearer ${TOKEN}" \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: slave-a-rollback-plan-20260730-001' \
  --data '{"operation":"rollback"}' \
  http://localhost/v1/control/jobs | jq .

curl --silent --show-error --unix-socket /run/timesync/api.sock \
  -H "Authorization: Bearer ${TOKEN}" \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: slave-a-rollback-20260730-001' \
  --data '{"operation":"rollback","dry_run":false,"confirm":true}' \
  http://localhost/v1/control/jobs | jq .
```

Submitting the same key and body returns the original job with
`"replayed": true` while the job remains in the retained store. The default
store retains up to 1,000 jobs and prunes the oldest terminal records. Reusing a
retained key with a different body returns HTTP `409`.

After a connection loss or HTTP `500`, retry the same body with the same key.
This resolves a job that reached durable storage before the response failed.
Use a new key for a deliberate retry of a terminal failed job.

Clear shell variables after the maintenance session:

```bash
unset TOKEN RESPONSE JOB_ID
```

## Client libraries and examples

The Go client supports TCP, Unix sockets, SSE cursors, and control jobs:

```go
client, err := timesyncclient.NewUnix("/run/timesync/api.sock")
if err != nil {
    return err
}
snapshot, err := client.Readiness(ctx)
```

Run the complete Go observer example:

```bash
go run ./examples/api/go
```

The Python example uses the standard library:

```bash
python3 examples/api/python/timesync_client.py \
  --unix-socket /run/timesync/api.sock
```

Set deadlines or cancellation on every request. Persist event cursors after
successful processing. Treat unknown fields as additive contract evolution.
