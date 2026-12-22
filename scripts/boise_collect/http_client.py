"""Fetch one public archive resource without redirect, proxy or cookie handlers."""

from __future__ import annotations

import http.client
import math
import signal
import threading
import urllib.request
from contextlib import contextmanager

from .collector import MAX_BODY, FetchError, Response, request_path, validated_origin


@contextmanager
def _deadline(seconds: float):
    # urllib's socket timeout starts over on each read.
    def expired(signum, frame):
        raise TimeoutError

    if threading.current_thread() is not threading.main_thread() or signal.getitimer(signal.ITIMER_REAL)[0]:
        raise FetchError("request_deadline_unavailable")

    previous = signal.signal(signal.SIGALRM, expired)
    try:
        signal.setitimer(signal.ITIMER_REAL, seconds)
        yield
    finally:
        signal.setitimer(signal.ITIMER_REAL, 0)
        signal.signal(signal.SIGALRM, previous)


class HTTPClient:
    def __init__(self, base_url: str, timeout: float = 15):
        self.base_url = validated_origin(base_url)
        if not math.isfinite(timeout) or timeout <= 0:
            raise ValueError("timeout must be finite and positive")
        self.timeout = timeout
        self.opener = urllib.request.OpenerDirector()
        self.opener.add_handler(urllib.request.HTTPHandler())
        self.opener.add_handler(urllib.request.HTTPSHandler())

    def get(self, kind: str, key: str) -> Response:
        request = urllib.request.Request(
            self.base_url + request_path(kind, key),
            headers={"Accept": "application/json", "Accept-Encoding": "identity",
                     "User-Agent": "Boise-History-Collector/1.0"},
        )
        status = retry_after = None
        try:
            with _deadline(self.timeout), self.opener.open(request, timeout=self.timeout) as response:
                status = response.status
                retry_after = response.headers.get("Retry-After")
                body = response.read(MAX_BODY + 1)
                if len(body) > MAX_BODY:
                    raise FetchError("body_too_large", status, retry_after)
                # A bounded HTTPResponse.read can return a short body without raising.
                if response.length:
                    raise FetchError("network_error", status, retry_after)
                return Response(status, body, retry_after)
        except (OSError, http.client.HTTPException):
            raise FetchError("network_error", status, retry_after) from None
