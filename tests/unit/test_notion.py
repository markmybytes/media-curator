"""Tests for the Notion client."""

from __future__ import annotations

import io
import json
from email.message import Message
from unittest.mock import Mock
from urllib.error import HTTPError

import pytest

from media_curator.services import (
    NotionClient,
    NotionConfig,
    NotionError,
    rich_text,
    status,
    title,
)


class _Response(io.BytesIO):
    """Minimal response context manager."""


def _client(
    monkeypatch: pytest.MonkeyPatch,
    response: bytes = b'{"object":"page","id":"page-1"}',
    side_effect: list[object] | BaseException | None = None,
) -> tuple[NotionClient, Mock]:
    client = NotionClient(NotionConfig("secret"))
    opener = Mock()
    if side_effect is not None:
        opener.open.side_effect = side_effect
    else:
        opener.open.return_value = _Response(response)
    monkeypatch.setattr(client, "_opener", opener)
    return client, opener


def _sleeps(monkeypatch: pytest.MonkeyPatch) -> list[float]:
    sleeps: list[float] = []
    monkeypatch.setattr("media_curator.services.time.sleep", sleeps.append)
    return sleeps


def _http_error_notion(
    code: int, body: bytes = b"error", *, retry_after: str | None = None
) -> HTTPError:
    headers = Message()
    if retry_after is not None:
        headers["Retry-After"] = retry_after
    return HTTPError(
        "https://api.notion.com/v1/pages/page-1",
        code,
        "error",
        headers,
        io.BytesIO(body),
    )


def test_get_page_sends_version_and_token(monkeypatch: pytest.MonkeyPatch) -> None:
    client, opener = _client(monkeypatch)
    page = client.get_page("page-1")
    request = opener.open.call_args.args[0]
    assert request.full_url == "https://api.notion.com/v1/pages/page-1"
    assert request.get_header("Authorization") == "Bearer secret"
    assert request.get_header("Notion-version") == "2026-12-01"
    assert page["id"] == "page-1"


def test_update_page_properties(monkeypatch: pytest.MonkeyPatch) -> None:
    client, opener = _client(monkeypatch)
    client.update_page_properties(
        "page-1", {"Status": status("Done"), "blocked_reason": rich_text("")}
    )
    request = opener.open.call_args.args[0]
    assert request.get_method() == "PATCH"
    assert json.loads(request.data)["properties"]["Status"]["status"]["name"] == "Done"


def test_query_data_source(monkeypatch: pytest.MonkeyPatch) -> None:
    client, opener = _client(monkeypatch, b'{"object":"list","results":[]}')
    client.query_data_source("source-1", page_size=25)
    request = opener.open.call_args.args[0]
    assert request.full_url.endswith("/v1/data_sources/source-1/query")
    assert json.loads(request.data)["page_size"] == 25


def test_rate_limit_error_includes_retry_after(monkeypatch: pytest.MonkeyPatch) -> None:
    client, _ = _client(
        monkeypatch,
        side_effect=_http_error_notion(429, b'{"code":"rate_limited"}', retry_after="12"),
    )
    sleeps = _sleeps(monkeypatch)
    with pytest.raises(NotionError, match="retry after 12s") as exc_info:
        client.get_page("page-1")
    assert exc_info.value.code == 429
    assert sleeps == [12.0, 12.0, 12.0]


def test_rich_text_keeps_empty_value_as_one_item() -> None:
    assert rich_text("")["rich_text"] == [{"text": {"content": ""}}]


def test_create_page_posts_data_source_parent(monkeypatch: pytest.MonkeyPatch) -> None:
    client, opener = _client(monkeypatch, b'{"object":"page","id":"page-new"}')
    page = client.create_page("source-1", {"Status": status("Downloading")})
    request = opener.open.call_args.args[0]
    assert request.full_url == "https://api.notion.com/v1/pages"
    assert request.get_method() == "POST"
    payload = json.loads(request.data)
    assert payload["parent"] == {"type": "data_source_id", "data_source_id": "source-1"}
    assert payload["properties"]["Status"]["status"]["name"] == "Downloading"
    assert page["id"] == "page-new"


def test_create_page_post_is_not_retried(monkeypatch: pytest.MonkeyPatch) -> None:
    client, opener = _client(
        monkeypatch, side_effect=[_http_error_notion(500, b"boom"), _Response(b"{}")]
    )
    sleeps = _sleeps(monkeypatch)
    with pytest.raises(NotionError, match="HTTP 500") as exc_info:
        client.create_page("source-1", {})
    assert exc_info.value.code == 500
    assert opener.open.call_count == 1
    assert sleeps == []


def test_non_json_response_is_reported(monkeypatch: pytest.MonkeyPatch) -> None:
    client, _ = _client(monkeypatch, b"<html>proxy page</html>")
    with pytest.raises(NotionError, match="Notion returned a non-JSON response") as exc_info:
        client.get_page("page-1")
    message = str(exc_info.value)
    assert "non-JSON response" in message
    assert "<html>proxy page</html>" in message


def test_title_builder() -> None:
    assert title("Show") == {"title": [{"text": {"content": "Show"}}]}


def test_notion_rest_calls_retry_429_with_retry_after(monkeypatch: pytest.MonkeyPatch) -> None:
    client, opener = _client(
        monkeypatch,
        side_effect=[_http_error_notion(429, retry_after="2"), _Response(b'{"id":"page-1"}')],
    )
    sleeps = _sleeps(monkeypatch)
    client.update_page_properties("page-1", {"Status": status("Done")})
    assert opener.open.call_count == 2
    assert sleeps == [2.0]


def test_query_data_source_post_is_retried_then_succeeds(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    client, opener = _client(
        monkeypatch,
        side_effect=[
            _http_error_notion(503, b"busy"),
            _Response(b'{"object":"list","results":[]}'),
        ],
    )
    sleeps = _sleeps(monkeypatch)
    response = client.query_data_source("source-1")
    assert response["object"] == "list"
    assert opener.open.call_count == 2
    assert sleeps == [0.5]


def test_get_5xx_is_retried_then_succeeds(monkeypatch: pytest.MonkeyPatch) -> None:
    client, opener = _client(
        monkeypatch,
        side_effect=[
            _http_error_notion(503, b"busy"),
            _Response(b'{"object":"page","id":"page-1"}'),
        ],
    )
    sleeps = _sleeps(monkeypatch)
    page = client.get_page("page-1")
    assert page["id"] == "page-1"
    assert opener.open.call_count == 2
    assert sleeps == [0.5]


def test_patch_5xx_is_retried_then_succeeds(monkeypatch: pytest.MonkeyPatch) -> None:
    client, opener = _client(
        monkeypatch,
        side_effect=[
            _http_error_notion(502, b"bad"),
            _Response(b'{"object":"page","id":"page-1"}'),
        ],
    )
    sleeps = _sleeps(monkeypatch)
    client.update_page_properties("page-1", {"Status": status("done")})
    assert opener.open.call_count == 2
    assert sleeps == [0.5]


def test_404_is_not_retried(monkeypatch: pytest.MonkeyPatch) -> None:
    client, opener = _client(monkeypatch, side_effect=[_http_error_notion(404, b"missing")])
    sleeps = _sleeps(monkeypatch)
    with pytest.raises(NotionError, match="HTTP 404") as exc_info:
        client.get_page("page-1")
    assert exc_info.value.code == 404
    assert opener.open.call_count == 1
    assert sleeps == []


def test_401_names_the_secret(monkeypatch: pytest.MonkeyPatch) -> None:
    client, opener = _client(monkeypatch, side_effect=[_http_error_notion(401, b"unauthorized")])
    with pytest.raises(NotionError, match=r"HTTP 401.*check MC_NOTION_TOKEN"):
        client.get_page("page-1")
    assert opener.open.call_count == 1


def test_429_honors_retry_after_and_retries(monkeypatch: pytest.MonkeyPatch) -> None:
    client, _ = _client(
        monkeypatch,
        side_effect=[
            _http_error_notion(429, retry_after="3"),
            _Response(b'{"object":"page","id":"page-1"}'),
        ],
    )
    sleeps = _sleeps(monkeypatch)
    page = client.get_page("page-1")
    assert page["id"] == "page-1"
    assert sleeps == [3.0]
