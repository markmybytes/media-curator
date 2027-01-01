"""Tests for the shared HTTP retry helper."""

from __future__ import annotations

import io
from email.message import Message
from typing import Any
from urllib.error import HTTPError, URLError
from urllib.request import Request

import pytest

from media_curator.services import (
    HTTPStatusError,
    is_retryable_method,
    request_with_retry,
)


class _Response(io.BytesIO):
    """Minimal response context manager."""


class _ScriptedOpener:
    """Return or raise scripted outcomes, one per open call."""

    def __init__(self, outcomes: list[object]) -> None:
        self.outcomes = outcomes
        self.calls = 0

    def open(self, request: Request, *, timeout: float) -> _Response:
        assert request.full_url == "https://example.test/x"
        assert timeout == 5.0
        outcome = self.outcomes[self.calls]
        self.calls += 1
        if isinstance(outcome, BaseException):
            raise outcome
        assert isinstance(outcome, bytes)
        return _Response(outcome)


def _error(code: int, body: bytes = b"", **headers: str) -> HTTPError:
    message = Message()
    for key, value in headers.items():
        message[key.replace("_", "-")] = value
    return HTTPError("https://example.test/x", code, "error", message, io.BytesIO(body))


def _request() -> Request:
    return Request("https://example.test/x")


def test_success_returns_body_without_sleep() -> None:
    opener: Any = _ScriptedOpener([b"ok"])
    sleeps: list[float] = []

    body = request_with_retry(opener, _request(), timeout=5.0, sleep=sleeps.append)

    assert body == b"ok"
    assert sleeps == []
    assert opener.calls == 1


@pytest.mark.parametrize(
    ("outcomes", "expected_sleeps"),
    [
        ([_error(503), _error(500, b"oops"), b"ok"], [0.5, 1.0]),
        ([_error(503, Retry_After="4"), b"ok"], [4.0]),
        ([_error(429, Retry_After="7"), b"ok"], [7.0]),
        ([_error(429), b"ok"], [0.5]),
    ],
)
def test_retry_then_success(outcomes: list[object], expected_sleeps: list[float]) -> None:
    opener: Any = _ScriptedOpener(outcomes)
    sleeps: list[float] = []

    body = request_with_retry(opener, _request(), timeout=5.0, attempts=3, sleep=sleeps.append)

    assert body == b"ok"
    assert opener.calls == len(expected_sleeps) + 1
    assert sleeps == expected_sleeps


def test_default_attempts_allows_three_retries() -> None:
    opener: Any = _ScriptedOpener([_error(503), _error(503), _error(503), b"ok"])
    sleeps: list[float] = []

    body = request_with_retry(opener, _request(), timeout=5.0, sleep=sleeps.append)

    assert body == b"ok"
    assert opener.calls == 4
    assert sleeps == [0.5, 1.0, 2.0]


@pytest.mark.parametrize(
    ("outcomes", "kwargs", "code", "detail", "retry_after", "expected_sleeps", "calls"),
    [
        (
            [_error(502, b"bad gateway") for _ in range(3)],
            {"attempts": 3},
            502,
            "bad gateway",
            None,
            [0.5, 1.0],
            3,
        ),
        ([_error(404, b"missing")], {"attempts": 3}, 404, "missing", None, [], 1),
        (
            [_error(429, Retry_After="3") for _ in range(3)],
            {"attempts": 3},
            429,
            "",
            3.0,
            [3.0, 3.0],
            3,
        ),
        ([_error(503), b"ok"], {"attempts": 3, "retry": False}, 503, "", None, [], 1),
    ],
)
def test_failures(
    outcomes: list[object],
    kwargs: dict[str, Any],
    code: int,
    detail: str,
    retry_after: float | None,
    expected_sleeps: list[float],
    calls: int,
) -> None:
    opener: Any = _ScriptedOpener(outcomes)
    sleeps: list[float] = []

    with pytest.raises(HTTPStatusError) as exc_info:
        request_with_retry(opener, _request(), timeout=5.0, sleep=sleeps.append, **kwargs)

    assert exc_info.value.code == code
    assert exc_info.value.detail == detail
    assert exc_info.value.retry_after == retry_after
    assert opener.calls == calls
    assert sleeps == expected_sleeps


@pytest.mark.parametrize(
    "failure",
    [
        TimeoutError("timed out"),
        URLError("unreachable"),
        ConnectionResetError("reset"),
    ],
)
def test_transient_transport_errors_retry_with_backoff(failure: BaseException) -> None:
    opener: Any = _ScriptedOpener([failure, failure, failure])
    sleeps: list[float] = []

    with pytest.raises(type(failure)):
        request_with_retry(opener, _request(), timeout=5.0, attempts=3, sleep=sleeps.append)

    assert opener.calls == 3
    assert sleeps == [0.5, 1.0]


def test_only_get_and_patch_are_retryable_methods() -> None:
    assert is_retryable_method("GET")
    assert is_retryable_method("patch")
    assert not is_retryable_method("POST")
    assert not is_retryable_method("DELETE")
    assert not is_retryable_method("PUT")
