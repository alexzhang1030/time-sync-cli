# Integration API implementation plan

1. Commit the verified read-only HTTP API foundation.
2. Define OpenAPI and AsyncAPI contracts, richer event envelopes, and replay.
3. Add Unix-socket serving, metrics, JSON transition logs, and package units.
4. Publish a Go client package and runnable Go/Python examples.
5. Add the authenticated, serialized, persistent control-plane job service.
6. Add API, operations, security, release, rollback, and ownership documents.
7. Add CI and local acceptance checks.
8. Run repository, race, vet, contract, package, and smoke-test gates.

Each step lands as a focused commit after its tests pass.
