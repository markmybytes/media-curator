"""Shared pytest fixtures."""

from __future__ import annotations

import pytest

from media_curator.fileops import FileOps


@pytest.fixture
def file_ops_real() -> FileOps:
    """Real FileOps instance (no dry-run)."""
    logs: list[str] = []
    fops = FileOps(dry_run=False, logger=logs.append)
    fops._test_logs = logs
    return fops


@pytest.fixture
def file_ops_dry() -> FileOps:
    """Dry-run FileOps instance."""
    logs: list[str] = []
    fops = FileOps(dry_run=True, logger=logs.append)
    fops._test_logs = logs
    return fops
