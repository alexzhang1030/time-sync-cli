# Changelog

All notable changes to this project are documented in this file.

## Unreleased

## [1.4.1] - 2026-08-27

### Changed

- PTP client and master templates use 1 Hz Sync/Delay_Req (`logSyncInterval 0`,
  `logMinDelayReqInterval 0`) instead of 8 Hz.
- PTP client `tx_timestamp_timeout` matches master at 100 ms so delayed igb/igc
  TX timestamps do not flap the port into FAULTY.

## [1.4.0] - 2026-07-30

### Added

- Stable `timesync wait-ready` command for scripts and systemd gates.
- Machine-readable `wait-ready --output json` snapshots on success and timeout.
- Versioned status, readiness, SSE event, metrics, and optional control APIs.
- Server-instance-scoped event IDs with bounded `Last-Event-ID` replay.
- Prometheus metrics and structured JSON transition logs.
- Unix-socket listener and hardened packaged observer service.
- Package lifecycle hooks that refresh active observers on upgrade and stop
  them on final removal.
- OpenAPI 3.1 and AsyncAPI 3.0 contracts with golden payload tests.
- Go client package and Go/Python integration examples.
- SSE cursor-preservation tests for the Python integration example.
- Bearer-authenticated, idempotent, persistent, serialized apply and rollback
  jobs with append-only audit records.
- Cross-process serialization for CLI, TUI, and API configuration mutations.
- API guide, operations runbook, architecture decision, release checklist,
  smoke tests, and live-host acceptance script.
