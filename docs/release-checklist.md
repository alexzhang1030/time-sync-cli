# Release Checklist

## Scope and compatibility

- [ ] Review commits and the complete diff from the previous release tag.
- [ ] Record user-visible behavior in `CHANGELOG.md`.
- [ ] Confirm `/v1` changes remain additive.
- [ ] Update `api/openapi.json` for HTTP changes.
- [ ] Update `api/asyncapi.json` for SSE changes.
- [ ] Update golden payloads when schema fields change.
- [ ] Review control-plane and systemd changes with the API code owner.

## Repository gates

```bash
go test -count=1 ./...
go test -race ./internal/api ./internal/control ./internal/readiness ./internal/cmd ./pkg/timesyncclient
go vet ./...
jq empty api/openapi.json api/asyncapi.json
python3 -m unittest discover -s examples/api/python -p 'test_*.py'
sh -n scripts/test-api-smoke.sh scripts/acceptance-api-host.sh
sh -n packaging/scripts/postinstall.sh packaging/scripts/preremove.sh packaging/scripts/postremove.sh
git diff --check
```

- [ ] Run the local Unix-socket smoke test:

  ```bash
  go build -o /tmp/timesync ./cmd/timesync
  scripts/test-api-smoke.sh /tmp/timesync
  ```

- [ ] Build both package formats for `amd64` and `arm64`.
- [ ] Inspect package contents for `/usr/bin/timesync`,
      `timesync-api.service`, the control drop-in example, and the sysusers
      file.
- [ ] Inspect package lifecycle scripts for upgrade restart and final-removal
      shutdown behavior.
- [ ] Verify the packaged systemd unit with `systemd-analyze verify`.

## Security and operations

- [ ] Review `docs/security.md` against the deployed listener and gateway.
- [ ] Confirm the packaged service starts in observer mode.
- [ ] Confirm the packaged socket is `0660` and owned by
      `root:timesync-api`.
- [ ] Confirm token and control-state permissions are owner-only.
- [ ] Exercise unauthorized, malformed, replayed, and conflicting control
      requests.
- [ ] Confirm logs omit bearer tokens and raw internal collection errors.
- [ ] Review the control-plane systemd drop-in and remote TLS gateway policy.
- [ ] Verify job persistence, restart recovery, serialization, and audit append.

## Live acceptance

Create one record per target and role:

| Field | Value |
| --- | --- |
| Host | |
| Architecture | |
| OS | |
| Package/version | |
| Binary SHA-256 | |
| Interface | |
| Role | |
| Source/master | |
| Operator | |
| UTC time | |

- [ ] Verify `chronyc`, `ptp4l`, `phc2sys`, `phc_ctl`, `pmc`, and `ethtool`.
- [ ] Verify PTP hardware timestamping for each PTP interface.
- [ ] Apply the reviewed role.
- [ ] Run `sudo timesync status` after every apply.
- [ ] Run `scripts/acceptance-api-host.sh`.
- [ ] Verify guard timer state for PTP roles.
- [ ] Capture chrony, ptp4l, and phc2sys journals.
- [ ] Exercise one SSE disconnect and cursor-based reconnect.
- [ ] Exercise a control dry-run when the deployment enables control.
- [ ] Record rollback evidence.

## Publish

- [ ] Create the signed or protected version tag.
- [ ] Confirm CI quality, cross-build, package-smoke, and package jobs.
- [ ] Download release artifacts and verify checksums.
- [ ] Install the published package on a fresh target.
- [ ] Verify `/usr/bin/timesync`, the observer unit, socket access, and API
      contracts from the published artifact.
- [ ] Publish release notes with compatibility and operator actions.
