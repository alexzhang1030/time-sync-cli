# API Operations Runbook

This runbook covers the packaged observer service, local access, remote
publishing, control-plane enablement, token rotation, audit review, rollback,
and live-host acceptance.

## Install and start the observer

The package installs `/usr/bin/timesync`, the systemd unit, and the
`timesync-api` system group.

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now timesync-api.service
systemctl is-enabled timesync-api.service
systemctl is-active timesync-api.service
sudo timesync status
```

Verify the Unix socket and endpoints:

```bash
sudo stat /run/timesync/api.sock
curl --unix-socket /run/timesync/api.sock \
  http://localhost/v1/status | jq .
curl --unix-socket /run/timesync/api.sock \
  --include http://localhost/v1/readiness
curl --unix-socket /run/timesync/api.sock \
  http://localhost/metrics
```

The observer unit uses socket mode `0660` and group `timesync-api`. Grant local
service access through group membership:

```bash
sudo usermod -aG timesync-api <service-user>
```

Start a new login session for the service user, then validate access under that
identity.

## Observe service health

```bash
systemctl status timesync-api.service
journalctl -u timesync-api.service -n 200 --no-pager
sudo timesync status
chronyc tracking
chronyc sources -v
```

The API logs readiness transitions and control job changes as JSON records.
Useful fields include `event_id`, `boot_id`, `event_type`, `health`,
`previous_health`, `reason`, `job_id`, `operation`, and `status`.

Prometheus should scrape `/metrics` through the local socket or a local proxy.
Alert on sustained readiness loss, collection-error growth, and excessive clock
offset for the configured role.

## Publish the read API remotely

Keep `timesync api` on its packaged Unix socket and proxy it through an
authenticated TLS gateway. Give the gateway process membership in
`timesync-api`.

For a dedicated loopback listener:

```bash
sudo timesync api --listen 127.0.0.1:8080
```

SSH forwarding provides an authenticated maintenance path:

```bash
ssh -L 8080:127.0.0.1:8080 <host>
curl http://127.0.0.1:8080/v1/readiness
```

A deployment that binds a network address uses `--allow-remote` plus a
TLS-terminating gateway, client authentication, source-network policy, request
limits, and access logs. The gateway should preserve streaming responses for
`/v1/events` and pass `Last-Event-ID`.

## Enable the control plane

The packaged unit starts as a hardened observer. Control jobs require root,
write access to time-sync configuration, and network interface inspection.

Create a root-owned token:

```bash
sudo install -d -m 0700 -o root -g root /etc/timesync-cli
sudo sh -c 'umask 077; openssl rand -hex 32 > /etc/timesync-cli/api.token'
sudo chown root:root /etc/timesync-cli/api.token
sudo chmod 0600 /etc/timesync-cli/api.token
```

Install the packaged example as a reviewed systemd drop-in:

```bash
sudo install -D -m 0644 -o root -g root \
  /usr/share/doc/timesync/examples/timesync-api-control.conf \
  /etc/systemd/system/timesync-api.service.d/control.conf
```

The drop-in contains:

```ini
[Service]
ExecStart=
ExecStart=/usr/bin/timesync api --unix-socket /run/timesync/api.sock --unix-socket-mode 0660 --unix-socket-group timesync-api --enable-control --control-token-file /etc/timesync-cli/api.token --control-state-dir /var/lib/timesync-api
StateDirectory=timesync-api
StateDirectoryMode=0700
TimeoutStopSec=2min
RestrictAddressFamilies=
RestrictAddressFamilies=AF_UNIX AF_NETLINK AF_INET AF_INET6
ReadWritePaths=
ReadWritePaths=/run/timesync /run/lock /var/lib/timesync-api /etc/timesync-cli /etc/systemd/system
```

Activate and verify:

```bash
sudo systemctl daemon-reload
sudo systemctl restart timesync-api.service
systemctl is-active timesync-api.service
journalctl -u timesync-api.service -n 100 --no-pager
```

The service rejects control startup under a non-root identity, with a token
owned by another user, with group/world token permissions, and on a network TCP
listener. Remote control traffic enters through an authenticated TLS gateway
connected to the Unix socket or loopback listener.

## Submit and supervise control jobs

Follow the request examples in [the API guide](api.md#control-jobs).

Operational sequence:

1. Submit a dry-run with a unique idempotency key.
2. Poll the job to `succeeded` and review the plan.
3. Submit the confirmed execution with a new key.
4. Poll the execution to a terminal state.
5. Run `sudo timesync status`.
6. For PTP, validate hardware timestamping, services, guard state, and journals.

Job records survive service restarts. A job found in `running` state during
startup becomes `failed` for operator review. Queue saturation returns HTTP
`503`. An idempotency-key conflict returns HTTP `409`.

## Rotate the control token

Generate a replacement in the same directory, set owner-only permissions,
atomically replace the active file, and restart the service:

```bash
sudo sh -c 'umask 077; openssl rand -hex 32 > /etc/timesync-cli/api.token.next'
sudo chown root:root /etc/timesync-cli/api.token.next
sudo chmod 0600 /etc/timesync-cli/api.token.next
sudo mv /etc/timesync-cli/api.token.next /etc/timesync-cli/api.token
sudo systemctl restart timesync-api.service
systemctl is-active timesync-api.service
```

Update authorized clients through the secret-distribution system. Record the
rotation time and operator in the deployment change record.

## Review jobs and audit records

```bash
sudo jq . /var/lib/timesync-api/jobs.json
sudo tail -n 100 /var/lib/timesync-api/audit.jsonl | jq .
sudo stat -c '%U %G %a %n' \
  /var/lib/timesync-api \
  /var/lib/timesync-api/jobs.json \
  /var/lib/timesync-api/audit.jsonl
```

Expected ownership is root and expected permissions are `0700` for the
directory and `0600` for files. Archive audit records through the host logging
pipeline according to the fleet retention policy.

## Disable the control plane

Remove the reviewed drop-in through the configuration-management system, then
reload and restart:

```bash
sudo mv \
  /etc/systemd/system/timesync-api.service.d/control.conf \
  /etc/systemd/system/timesync-api.service.d/control.conf.disabled
sudo systemctl daemon-reload
sudo systemctl restart timesync-api.service
systemctl is-active timesync-api.service
```

The packaged observer unit resumes with `/run/timesync/api.sock`. Preserve the
job and audit directory according to the retention policy.

## Incident response

For an unexpected clock role or source:

1. Restrict socket and gateway access to the operator group.
2. Capture `jobs.json`, `audit.jsonl`, API journals, and time-service journals.
3. Read the latest job and its post-execution validation.
4. Submit a rollback dry-run and review the restore plan.
5. Execute confirmed rollback under the change owner.
6. Run the role-specific acceptance checks below.
7. Rotate the control token and reconcile gateway authorization.

Direct CLI rollback remains available:

```bash
sudo timesync rollback
sudo timesync status
```

## Live-host acceptance

Record the target host, interface, intended role, source, package version,
binary checksum, operator, and UTC timestamp before applying a role.

Common checks:

```bash
command -v chronyc
command -v ptp4l
command -v phc2sys
command -v phc_ctl
command -v pmc
command -v ethtool
sudo timesync doctor
sudo timesync status
```

PTP hardware check:

```bash
sudo ethtool -T <iface>
```

Apply the reviewed role:

```bash
sudo timesync apply master --iface <master-iface> --ptp \
  --ntp-pool cn.pool.ntp.org --ntp-serve-cidr <ptp-cidr> --yes

sudo timesync apply client --iface <slave-a-iface> \
  --source <master-ip> --ptp --yes
```

Run acceptance after every apply:

```bash
sudo timesync status
sudo timesync guard-ptp
systemctl is-enabled timesync-ptp-guard.timer
systemctl is-active timesync-ptp-guard.timer
chronyc sources -v
chronyc tracking
journalctl -u chrony -n 100 --no-pager
journalctl -u ptp4l -n 120 --no-pager
journalctl -u phc2sys -n 80 --no-pager
sudo tcpdump -ni <iface> 'udp port 319 or udp port 320'
```

Validate the installed API:

```bash
scripts/acceptance-api-host.sh /run/timesync/api.sock
```

Attach command output and any rollback action to the release acceptance record.
