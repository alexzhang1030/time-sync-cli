# nfpm package template — render with envsubst (VERSION, ARCH).
name: timesync
arch: ${ARCH}
platform: linux
version: ${VERSION}
version_schema: semver
section: utils
priority: optional
maintainer: "Alex <49969959+alexzhang1030@users.noreply.github.com>"
description: |
  Linux CLI for NTP/PTP time synchronization management on robots,
  industrial PCs, and embedded Linux deployments.
vendor: Alex Zhang
homepage: https://github.com/alexzhang1030/time-sync-cli
license: MIT

depends:
  - chrony
  - ethtool

recommends:
  - linuxptp

contents:
  - src: "${BINARY}"
    dst: /usr/bin/timesync
    file_info:
      mode: 0755
  - src: packaging/systemd/timesync-api.service
    dst: /usr/lib/systemd/system/timesync-api.service
    file_info:
      mode: 0644
  - src: packaging/sysusers/time-sync-cli.conf
    dst: /usr/lib/sysusers.d/time-sync-cli.conf
    file_info:
      mode: 0644
  - src: packaging/systemd/timesync-api-control.conf.example
    dst: /usr/share/doc/timesync/examples/timesync-api-control.conf
    file_info:
      mode: 0644

scripts:
  postinstall: packaging/scripts/postinstall.sh
  preremove: packaging/scripts/preremove.sh
  postremove: packaging/scripts/postremove.sh

deb:
  compression: gzip

rpm:
  compression: gzip
