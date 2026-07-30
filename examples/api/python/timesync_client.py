#!/usr/bin/env python3
"""Read time-sync-cli readiness and SSE events with the Python standard library."""

from __future__ import annotations

import argparse
import http.client
import json
import socket
import sys
from collections.abc import Iterator
from urllib.parse import urlsplit

MAX_RESPONSE_BYTES = 4 * 1024 * 1024


class UnixHTTPConnection(http.client.HTTPConnection):
    def __init__(self, socket_path: str) -> None:
        super().__init__("localhost")
        self.socket_path = socket_path

    def connect(self) -> None:
        connection = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        connection.connect(self.socket_path)
        self.sock = connection


class TimeSyncClient:
    def __init__(self, base_url: str | None, socket_path: str) -> None:
        self.base_url = base_url
        self.socket_path = socket_path

    def readiness(self) -> dict[str, object]:
        connection = self._connection()
        try:
            connection.request("GET", self._path("/v1/readiness"), headers={"Accept": "application/json"})
            response = connection.getresponse()
            body = response.read(MAX_RESPONSE_BYTES + 1)
            if len(body) > MAX_RESPONSE_BYTES:
                raise RuntimeError("readiness response exceeds 4 MiB")
            payload = json.loads(body)
            if response.status in (200, 503) and "schema_version" in payload:
                return payload
            raise RuntimeError(f"HTTP {response.status}: {payload}")
        finally:
            connection.close()

    def events(self, last_event_id: str = "") -> Iterator[tuple[str, dict[str, object]]]:
        connection = self._connection()
        headers = {"Accept": "text/event-stream"}
        if last_event_id:
            headers["Last-Event-ID"] = last_event_id
        connection.request("GET", self._path("/v1/events"), headers=headers)
        response = connection.getresponse()
        if response.status != 200:
            payload = response.read(1024 * 1024).decode("utf-8", errors="replace")
            connection.close()
            raise RuntimeError(f"HTTP {response.status}: {payload}")
        try:
            event_id = last_event_id
            event_name = ""
            data: list[str] = []
            data_bytes = 0
            while line := response.fp.readline(MAX_RESPONSE_BYTES + 1):
                if len(line) > MAX_RESPONSE_BYTES:
                    raise RuntimeError("SSE line exceeds 4 MiB")
                text = line.decode("utf-8").rstrip("\r\n")
                if text == "":
                    if data:
                        payload = json.loads("\n".join(data))
                        payload_type = str(payload.get("type", event_name))
                        if event_name and payload_type != event_name:
                            raise RuntimeError("SSE event name differs from payload type")
                        yield event_id, payload
                    event_name, data, data_bytes = "", [], 0
                    continue
                if text.startswith(":"):
                    continue
                field, separator, value = text.partition(":")
                if separator and value.startswith(" "):
                    value = value[1:]
                if field == "id":
                    if "\x00" not in value:
                        event_id = value
                elif field == "event":
                    event_name = value
                elif field == "data":
                    data_bytes += len(value.encode("utf-8"))
                    if data_bytes > MAX_RESPONSE_BYTES:
                        raise RuntimeError("SSE event exceeds 4 MiB")
                    data.append(value)
        finally:
            connection.close()

    def _connection(self) -> http.client.HTTPConnection:
        if self.base_url:
            parsed = urlsplit(self.base_url)
            if parsed.scheme not in ("http", "https") or not parsed.hostname:
                raise ValueError("base URL must use http or https and include a host")
            connection_type = http.client.HTTPSConnection if parsed.scheme == "https" else http.client.HTTPConnection
            return connection_type(parsed.hostname, parsed.port)
        return UnixHTTPConnection(self.socket_path)

    def _path(self, path: str) -> str:
        if not self.base_url:
            return path
        prefix = urlsplit(self.base_url).path.rstrip("/")
        return prefix + path


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--base-url", help="TCP API URL, such as http://127.0.0.1:8080")
    parser.add_argument("--unix-socket", default="/run/timesync/api.sock")
    args = parser.parse_args()

    client = TimeSyncClient(args.base_url, args.unix_socket)
    print(json.dumps(client.readiness(), indent=2))
    cursor = ""
    for cursor, event in client.events(cursor):
        print(json.dumps({"event_id": cursor, "event": event}, indent=2))
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (OSError, RuntimeError, ValueError, json.JSONDecodeError) as error:
        print(error, file=sys.stderr)
        raise SystemExit(1) from error
