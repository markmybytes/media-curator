"""HTTP retry helper plus the minimal Notion and qBittorrent clients."""

from __future__ import annotations

import base64
import json
import os
import time
import urllib.parse
from collections.abc import Callable
from dataclasses import dataclass
from datetime import UTC, datetime
from email.utils import parsedate_to_datetime
from http.cookiejar import CookieJar
from pathlib import Path
from typing import Any
from urllib.error import HTTPError, URLError
from urllib.parse import urlencode
from urllib.request import HTTPCookieProcessor, OpenerDirector, Request, build_opener

from media_curator.fileops import atomic_write_bytes

DEFAULT_RETRIES = 3
DEFAULT_ATTEMPTS = DEFAULT_RETRIES + 1
BASE_BACKOFF_SECONDS = 0.5
RETRYABLE_METHODS = frozenset({"GET", "PATCH"})

_LOGIN_PATH = "/api/v2/auth/login"
_APP_AUTH_MODES = ("auto", "none", "cookie", "bearer")

_COMPLETE_STATES = frozenset(
    {
        "uploading",
        "stalledUP",
        "forcedUP",
        "queuedUP",
        "pausedUP",
        "stoppedUP",
    }
)


class HTTPStatusError(RuntimeError):
    """Raised when an HTTP response has a non-success status code."""

    def __init__(self, code: int, detail: str, *, retry_after: float | None = None) -> None:
        self.code = code
        self.detail = detail
        self.retry_after = retry_after
        super().__init__(f"HTTP {code}: {detail}")


def is_retryable_method(method: str) -> bool:
    """Only read-only GETs and idempotent PATCHes may be retried."""
    return method.upper() in RETRYABLE_METHODS


def _retry_after_seconds(exc: HTTPError) -> float | None:
    """Parse a Retry-After header as seconds or an HTTP date."""
    headers = exc.headers
    if headers is None:
        return None
    raw = headers.get("Retry-After")
    if raw is None:
        return None
    text = str(raw).strip()
    try:
        return max(0.0, float(text))
    except ValueError:
        pass
    try:
        target = parsedate_to_datetime(text)
    except TypeError, ValueError:
        return None
    if target.tzinfo is None:
        target = target.replace(tzinfo=UTC)
    return max(0.0, (target - datetime.now(UTC)).total_seconds())


def _backoff(attempt: int) -> float:
    """Exponential backoff for a 1-based attempt number."""
    return BASE_BACKOFF_SECONDS * float(2 ** (attempt - 1))


def request_with_retry(
    opener: OpenerDirector,
    request: Request,
    *,
    timeout: float,
    attempts: int = DEFAULT_ATTEMPTS,
    retry: bool = True,
    sleep: Callable[[float], None] | None = None,
) -> bytes:
    """Open ``request`` and return the body, retrying transient failures."""
    waiter = sleep or time.sleep
    attempt = 1
    while True:
        try:
            with opener.open(request, timeout=timeout) as response:
                body: bytes = response.read()
                return body
        except HTTPError as exc:
            detail = exc.read().decode("utf-8", errors="replace")
            retry_after = _retry_after_seconds(exc)
            retryable = exc.code == 429 or 500 <= exc.code < 600
            if not retry or not retryable or attempt >= attempts:
                raise HTTPStatusError(exc.code, detail, retry_after=retry_after) from exc
            wait = retry_after if retry_after is not None else _backoff(attempt)
            waiter(wait)
        except URLError, TimeoutError, ConnectionResetError:
            if not retry or attempt >= attempts:
                raise
            waiter(_backoff(attempt))
        attempt += 1


class NotionError(RuntimeError):
    """Raised when Notion rejects a request."""

    def __init__(self, message: str, *, code: int | None = None, detail: str | None = None) -> None:
        self.code = code
        self.detail = detail
        super().__init__(message)


@dataclass(frozen=True)
class NotionConfig:
    """Connection settings for Notion."""

    token: str
    api_version: str = "2026-12-01"
    timeout: float = 30.0


class NotionClient:
    """Synchronous Notion REST client."""

    def __init__(self, config: NotionConfig) -> None:
        self.config = config
        self._opener = build_opener()

    def _request(
        self,
        path: str,
        *,
        method: str = "GET",
        payload: dict[str, Any] | None = None,
        retry: bool = True,
    ) -> dict[str, Any]:
        body = json.dumps(payload).encode("utf-8") if payload is not None else None
        request = Request(
            f"https://api.notion.com{path}",
            data=body,
            headers={
                "Authorization": f"Bearer {self.config.token}",
                "Notion-Version": self.config.api_version,
                "Content-Type": "application/json",
                "Accept": "application/json",
            },
            method=method,
        )
        return self._send(request, retry=retry)

    def _send(self, request: Request, *, retry: bool = False) -> dict[str, Any]:
        try:
            response_body = request_with_retry(
                self._opener,
                request,
                timeout=self.config.timeout,
                retry=retry,
            )
        except HTTPStatusError as exc:
            suffix = ""
            if exc.retry_after is not None:
                suffix = f"; retry after {_seconds_text(exc.retry_after)}s"
            raise NotionError(
                f"Notion HTTP {exc.code}{suffix}: {exc.detail}",
                code=exc.code,
                detail=exc.detail,
            ) from exc
        except URLError as exc:
            raise NotionError(f"Notion connection failed: {exc.reason}") from exc
        except (TimeoutError, ConnectionResetError) as exc:
            raise NotionError(f"Notion connection failed: {exc}") from exc

        if not response_body:
            return {}
        try:
            value: Any = json.loads(response_body)
        except json.JSONDecodeError as exc:
            preview = response_body[:120].decode("utf-8", errors="replace")
            raise NotionError(
                f"Notion returned a non-JSON response: {exc}; body starts with: {preview!r}"
            ) from exc
        if not isinstance(value, dict):
            raise NotionError("Notion returned a non-object response")
        return value

    def get_page(self, page_id: str) -> dict[str, Any]:
        """Retrieve a page."""
        return self._request(f"/v1/pages/{page_id}")

    def create_page(
        self,
        data_source_id: str,
        properties: dict[str, Any],
    ) -> dict[str, Any]:
        """Create a page in a data source (non-idempotent, never retried)."""
        return self._request(
            "/v1/pages",
            method="POST",
            payload={
                "parent": {"type": "data_source_id", "data_source_id": data_source_id},
                "properties": properties,
            },
            retry=False,
        )

    def update_page_properties(
        self,
        page_id: str,
        properties: dict[str, Any],
    ) -> dict[str, Any]:
        """Update only the supplied page properties."""
        return self._request(
            f"/v1/pages/{page_id}",
            method="PATCH",
            payload={"properties": properties},
        )

    def query_data_source(
        self,
        data_source_id: str,
        *,
        filter_value: dict[str, Any] | None = None,
        sorts: list[dict[str, str]] | None = None,
        start_cursor: str | None = None,
        page_size: int = 100,
        property_names: list[str] | None = None,
    ) -> dict[str, Any]:
        """Query a Notion data source (read-only POST, safe to retry)."""
        query = ""
        if property_names:
            query = "?" + urllib.parse.urlencode(
                [("filter_properties", name) for name in property_names]
            )
        payload: dict[str, Any] = {"page_size": page_size}
        if filter_value is not None:
            payload["filter"] = filter_value
        if sorts is not None:
            payload["sorts"] = sorts
        if start_cursor is not None:
            payload["start_cursor"] = start_cursor
        return self._request(
            f"/v1/data_sources/{data_source_id}/query{query}",
            method="POST",
            payload=payload,
            retry=True,
        )


def _seconds_text(value: float) -> str:
    """Render a retry delay without a trailing .0 when integral."""
    return str(int(value)) if float(value).is_integer() else str(value)


def title(value: str) -> dict[str, Any]:
    """Build a Notion title property value."""
    return {"title": [{"text": {"content": value}}]}


def rich_text(value: str) -> dict[str, Any]:
    """Build a Notion rich-text property value."""
    return {"rich_text": [{"text": {"content": value}}]}


def number(value: int | float) -> dict[str, Any]:
    """Build a Notion number property value."""
    return {"number": value}


def select(name: str) -> dict[str, Any]:
    """Build a Notion select property value."""
    return {"select": {"name": name}}


def status(name: str) -> dict[str, Any]:
    """Build a Notion status property value."""
    return {"status": {"name": name}}


def url(value: str) -> dict[str, Any]:
    """Build a Notion URL property value."""
    return {"url": value}


class QBitError(RuntimeError):
    """Raised when qBittorrent rejects a request."""

    def __init__(self, message: str, *, code: int | None = None, detail: str | None = None) -> None:
        self.code = code
        self.detail = detail
        super().__init__(message)


@dataclass(frozen=True)
class QBitConfig:
    """Connection settings for qBittorrent and its optional auth proxy."""

    base_url: str
    timeout: float = 30.0
    proxy_user: str | None = None
    proxy_password: str | None = None
    app_auth: str = "auto"
    api_key: str | None = None
    username: str | None = None
    password: str | None = None

    def __post_init__(self) -> None:
        """Resolve the app auth mode and reject impossible combinations."""
        if bool(self.proxy_user) != bool(self.proxy_password):
            raise ValueError(
                "Proxy Basic auth requires both MC_QBIT_PROXY_USER and MC_QBIT_PROXY_PASSWORD"
            )
        mode = self.app_auth
        if mode not in _APP_AUTH_MODES:
            raise ValueError(
                f"Invalid MC_QBIT_AUTH {mode!r}; expected one of {', '.join(_APP_AUTH_MODES)}"
            )
        if mode == "auto":
            if self.api_key:
                mode = "bearer"
            elif self.username and self.password:
                mode = "cookie"
            else:
                mode = "none"
        if mode == "none":
            if self.api_key or self.username or self.password:
                raise ValueError(
                    "MC_QBIT_AUTH=none conflicts with MC_QBIT_API_KEY, MC_QBIT_USER "
                    "or MC_QBIT_PASSWORD"
                )
        elif mode == "bearer":
            if not self.api_key:
                raise ValueError("MC_QBIT_AUTH=bearer requires MC_QBIT_API_KEY")
        else:
            if not (self.username and self.password):
                raise ValueError("MC_QBIT_AUTH=cookie requires MC_QBIT_USER and MC_QBIT_PASSWORD")
        if self.proxy_user and mode == "bearer":
            raise ValueError(
                "Proxy Basic auth and qBittorrent Bearer auth cannot share the Authorization "
                "header; use cookie login behind the proxy, a separate API ingress, or a "
                "proxy API-key header"
            )
        object.__setattr__(self, "app_auth", mode)


def qbit_config_from_env(get: Callable[[str], str | None] | None = None) -> QBitConfig:
    """Build qBittorrent config from the environment, blank values read as unset."""
    source = get or os.environ.get
    base_url = source("MC_QBIT_URL")
    if not base_url:
        raise ValueError("MC_QBIT_URL is required")
    return QBitConfig(
        base_url=base_url,
        app_auth=source("MC_QBIT_AUTH") or "auto",
        api_key=source("MC_QBIT_API_KEY") or None,
        username=source("MC_QBIT_USER") or None,
        password=source("MC_QBIT_PASSWORD") or None,
        proxy_user=source("MC_QBIT_PROXY_USER") or None,
        proxy_password=source("MC_QBIT_PROXY_PASSWORD") or None,
    )


@dataclass(frozen=True)
class TorrentStatus:
    """qBittorrent torrent state needed by the worker."""

    hash: str
    name: str
    state: str
    progress: float
    completion_on: int
    content_path: str
    size: int
    save_path: str = ""

    @property
    def is_complete(self) -> bool:
        """Whether the torrent is safe to organize."""
        return self.progress >= 1 and self.completion_on > 0 and self.state in _COMPLETE_STATES

    def snapshot(self) -> dict[str, object]:
        """JSON-safe torrent state shared by status and qbit list."""
        return {
            "hash": self.hash,
            "name": self.name,
            "state": self.state,
            "progress": self.progress,
            "completion_on": self.completion_on,
            "content_path": self.content_path,
            "size": self.size,
            "complete": self.is_complete,
        }

    @classmethod
    def from_dict(cls, value: dict[str, Any]) -> TorrentStatus:
        """Build a status from qBittorrent JSON."""
        return cls(
            hash=str(value["hash"]),
            name=str(value["name"]),
            state=str(value["state"]),
            progress=float(value["progress"]),
            completion_on=int(value.get("completion_on", 0)),
            content_path=str(value.get("content_path", "")),
            size=int(value.get("size", 0)),
            save_path=str(value.get("save_path", "")),
        )


def _json_list(body: bytes, label: str) -> list[Any]:
    try:
        value: Any = json.loads(body)
    except json.JSONDecodeError as exc:
        preview = body[:120].decode("utf-8", errors="replace")
        raise QBitError(
            f"qBittorrent returned a non-JSON response: {exc}; body starts with: {preview!r}"
        ) from exc
    if not isinstance(value, list):
        raise QBitError(f"qBittorrent returned an invalid {label} list")
    return value


class QBitClient:
    """Synchronous qBittorrent WebAPI client."""

    def __init__(self, config: QBitConfig) -> None:
        self.config = config
        self._base_url = config.base_url.rstrip("/")
        self._cookie_jar = CookieJar()
        self._opener = build_opener(HTTPCookieProcessor(self._cookie_jar))
        self._logged_in = False

    def _headers(self, content_type: str | None = None) -> dict[str, str]:
        """Build request headers, never emitting two Authorization schemes."""
        headers = {
            "Referer": f"{self._base_url}/",
            "Origin": self._base_url,
        }
        if self.config.proxy_user:
            credentials = f"{self.config.proxy_user}:{self.config.proxy_password}"
            token = base64.b64encode(credentials.encode("utf-8")).decode("ascii")
            headers["Authorization"] = f"Basic {token}"
        elif self.config.app_auth == "bearer":
            headers["Authorization"] = f"Bearer {self.config.api_key}"
        if content_type is not None:
            headers["Content-Type"] = content_type
        return headers

    def _login_checked(self) -> None:
        """Run the cookie login, converting any failure into QBitError."""
        try:
            self._login()
        except QBitError:
            raise
        except HTTPStatusError as exc:
            raise QBitError(
                f"qBittorrent HTTP {exc.code}: {exc.detail}",
                code=exc.code,
                detail=exc.detail,
            ) from exc
        except URLError as exc:
            raise QBitError(f"qBittorrent connection failed: {exc.reason}") from exc
        except (TimeoutError, ConnectionResetError) as exc:
            raise QBitError(f"qBittorrent connection failed: {exc}") from exc

    def _login(self) -> None:
        """Log in with the cookie flow; the SID lands in the cookie jar."""
        body = urlencode(
            {"username": self.config.username, "password": self.config.password}
        ).encode("utf-8")
        response = self._request(
            _LOGIN_PATH,
            data=body,
            headers=self._headers("application/x-www-form-urlencoded"),
        )
        text = response.decode("utf-8", errors="replace").strip()
        if text not in ("", "Ok."):
            raise QBitError(f"qBittorrent login failed: {text or 'empty response'}")
        self._logged_in = True

    def _request(
        self,
        path: str,
        *,
        data: bytes | None = None,
        headers: dict[str, str] | None = None,
        method: str | None = None,
    ) -> bytes:
        effective_method = (method or ("POST" if data is not None else "GET")).upper()
        if self.config.app_auth == "cookie" and not self._logged_in and path != _LOGIN_PATH:
            self._login_checked()
        retry = is_retryable_method(effective_method)
        relogin_allowed = self.config.app_auth == "cookie" and path != _LOGIN_PATH and retry
        relogin_used = False
        while True:
            request = Request(
                f"{self._base_url}{path}",
                data=data,
                headers=headers or self._headers(),
                method=effective_method,
            )
            try:
                return request_with_retry(
                    self._opener,
                    request,
                    timeout=self.config.timeout,
                    retry=retry,
                )
            except HTTPStatusError as exc:
                if exc.code in (401, 403) and relogin_allowed and not relogin_used:
                    relogin_used = True
                    self._logged_in = False
                    self._login_checked()
                    continue
                raise QBitError(
                    f"qBittorrent HTTP {exc.code}: {exc.detail}",
                    code=exc.code,
                    detail=exc.detail,
                ) from exc
            except URLError as exc:
                raise QBitError(f"qBittorrent connection failed: {exc.reason}") from exc
            except (TimeoutError, ConnectionResetError) as exc:
                raise QBitError(f"qBittorrent connection failed: {exc}") from exc

    def torrents(self, hashes: list[str] | None = None) -> list[TorrentStatus]:
        """List torrents, optionally filtered by hash."""
        path = "/api/v2/torrents/info"
        if hashes:
            path = f"{path}?{urlencode({'hashes': '|'.join(hashes)})}"
        value = _json_list(self._request(path), "torrent")
        return [TorrentStatus.from_dict(item) for item in value if isinstance(item, dict)]

    def torrent_files(self, torrent_hash: str) -> list[dict[str, Any]]:
        """List a torrent's files with selection priority (read-only)."""
        body = self._request(f"/api/v2/torrents/files?{urlencode({'hash': torrent_hash})}")
        value = _json_list(body, "file")
        files: list[dict[str, Any]] = []
        for item in value:
            if not isinstance(item, dict):
                continue
            raw_path = item.get("path") or item.get("name") or ""
            files.append(
                {
                    "index": int(item.get("index", 0) or 0),
                    "path": str(raw_path),
                    "size": int(item.get("size", 0) or 0),
                    "priority": int(item.get("priority", 0) or 0),
                }
            )
        return files

    def export_torrent(self, torrent_hash: str, destination: Path) -> None:
        """Download the .torrent file for a hash and write it atomically."""
        body = self._request(f"/api/v2/torrents/export?{urlencode({'hash': torrent_hash})}")
        if not body:
            raise QBitError(f"qBittorrent returned an empty torrent for {torrent_hash}")
        atomic_write_bytes(destination, body)


def selected_summary(files: list[dict[str, Any]]) -> dict[str, int]:
    """Count selected files; qBittorrent priority 0 means unselected."""
    selected = sum(1 for item in files if int(item.get("priority", 0) or 0) != 0)
    return {"selected": selected, "total": len(files)}
