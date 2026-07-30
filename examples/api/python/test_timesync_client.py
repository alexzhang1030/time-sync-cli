from __future__ import annotations

import io
import unittest

from timesync_client import TimeSyncClient


class FakeResponse:
    status = 200

    def __init__(self, payload: bytes) -> None:
        self.fp = io.BytesIO(payload)


class FakeConnection:
    def __init__(self, payload: bytes) -> None:
        self.response = FakeResponse(payload)
        self.closed = False

    def request(self, method: str, path: str, headers: dict[str, str]) -> None:
        if method != "GET" or path != "/v1/events":
            raise AssertionError((method, path, headers))

    def getresponse(self) -> FakeResponse:
        return self.response

    def close(self) -> None:
        self.closed = True


class TimeSyncClientTests(unittest.TestCase):
    def test_event_cursor_survives_snapshot_without_id(self) -> None:
        payload = b"\n".join(
            [
                b"id: test-boot:2",
                b"event: ready",
                b'data: {"type":"ready"}',
                b"",
                b"event: snapshot",
                b'data: {"type":"snapshot"}',
                b"",
                b"",
            ]
        )
        connection = FakeConnection(payload)
        client = TimeSyncClient(None, "/run/timesync/api.sock")
        client._connection = lambda: connection  # type: ignore[method-assign]

        events = list(client.events("test-boot:1"))

        self.assertEqual(
            events,
            [
                ("test-boot:2", {"type": "ready"}),
                ("test-boot:2", {"type": "snapshot"}),
            ],
        )
        self.assertTrue(connection.closed)


if __name__ == "__main__":
    unittest.main()
