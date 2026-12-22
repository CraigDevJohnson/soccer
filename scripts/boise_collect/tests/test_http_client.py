"""Check the collector's HTTP boundary against loopback responses."""

import signal
import time
import unittest

from scripts.boise_collect.collector import MAX_BODY, FetchError, request_path
from scripts.boise_collect.http_client import HTTPClient
from scripts.boise_collect.tests.test_collector import FixtureServer


class HTTPClientTests(unittest.TestCase):
    def test_only_known_origins_paths_and_finite_timeouts(self):
        for origin in ("https://example.invalid", "http://localhost/path", "http://user@localhost"):
            with self.subTest(origin=origin), self.assertRaises(ValueError):
                HTTPClient(origin)
        with FixtureServer({}) as server:
            for timeout in (0, -1, float("inf"), float("nan")):
                with self.subTest(timeout=timeout), self.assertRaises(ValueError):
                    HTTPClient(server.origin, timeout)
            client = HTTPClient(server.origin)
            for kind, key in (("day", "yesterday"), ("catalog", "other"), ("division", "11?foo")):
                with self.subTest(kind=kind), self.assertRaises(ValueError):
                    client.get(kind, key)
            self.assertEqual(server.calls, [])

    def test_preserves_original_bytes_through_the_limit(self):
        path = request_path("division", "11")
        with FixtureServer({}) as server:
            client = HTTPClient(server.origin)
            for size in (100 * 1024, 1024 * 1024, MAX_BODY - 1, MAX_BODY):
                with self.subTest(size=size):
                    body = b'{"padding":"' + b'a' * (size - 14) + b'"}'
                    server.routes[path] = (200, body, {"Content-Type": "application/json"})
                    response = client.get("division", "11")
                    self.assertEqual(response.status, 200)
                    self.assertEqual(response.body, body)
                    self.assertEqual(len(response.body), size)

    def test_an_existing_timer_is_neither_displaced_nor_silently_used(self):
        with FixtureServer({}) as server:
            client = HTTPClient(server.origin)
            signal.setitimer(signal.ITIMER_REAL, 60)
            try:
                with self.assertRaisesRegex(FetchError, "request_deadline_unavailable"):
                    client.get("catalog", "upcoming")
                self.assertGreater(signal.getitimer(signal.ITIMER_REAL)[0], 0)
            finally:
                signal.setitimer(signal.ITIMER_REAL, 0)
            self.assertEqual(server.calls, [])

    def test_timeout_bounds_a_response_that_keeps_sending_bytes(self):
        def drip(handler):
            handler.send_response(200)
            handler.send_header("Content-Length", "40")
            handler.end_headers()
            try:
                for _ in range(40):
                    handler.wfile.write(b"x")
                    time.sleep(0.025)
            except ConnectionError:
                pass

        previous = signal.getsignal(signal.SIGALRM)
        with FixtureServer({request_path("catalog", "upcoming"): drip}) as server:
            with self.assertRaisesRegex(FetchError, "network_error"):
                HTTPClient(server.origin, timeout=0.25).get("catalog", "upcoming")
            self.assertEqual(len(server.calls), 1)
        self.assertEqual(signal.getsignal(signal.SIGALRM), previous)
        self.assertEqual(signal.getitimer(signal.ITIMER_REAL), (0, 0))
