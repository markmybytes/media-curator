"""Unit tests for FileOps and atomic write helpers."""

from __future__ import annotations

from pathlib import Path
from types import SimpleNamespace
from typing import Literal

import pytest

from media_curator.fileops import FileOps, atomic_write_text


@pytest.mark.parametrize("name", ["test_dir", "a/b/c"])
def test_ensure_dir_creates_and_is_idempotent(tmp_path: Path, name: str) -> None:
    fops = FileOps(dry_run=False, logger=lambda _line: None)
    target = tmp_path / name
    fops.ensure_dir(target)
    fops.ensure_dir(target)
    assert target.is_dir()


def test_ensure_dir_dry_run_no_creation(tmp_path: Path) -> None:
    target = tmp_path / "test_dir"
    FileOps(dry_run=True).ensure_dir(target)
    assert not target.exists()


def test_move_file_moves_and_creates_parent(tmp_path: Path) -> None:
    src = tmp_path / "source.txt"
    dst = tmp_path / "nested" / "dest.txt"
    src.write_text("content")
    FileOps(dry_run=False).move_file(src, dst)
    assert not src.exists()
    assert dst.read_text() == "content"


def test_move_file_dry_run_no_move(tmp_path: Path) -> None:
    src = tmp_path / "source.txt"
    dst = tmp_path / "dest.txt"
    src.write_text("content")
    FileOps(dry_run=True).move_file(src, dst)
    assert src.exists()
    assert not dst.exists()


def test_move_file_skips_existing_destination(tmp_path: Path) -> None:
    src = tmp_path / "source.txt"
    dst = tmp_path / "dest.txt"
    src.write_text("source content")
    dst.write_text("dest content")
    FileOps(dry_run=False).move_file(src, dst)
    assert src.exists()
    assert dst.read_text() == "dest content"


def test_move_file_skips_same_path(tmp_path: Path) -> None:
    src = tmp_path / "file.txt"
    src.write_text("content")
    FileOps(dry_run=False).move_file(src, src)
    assert src.exists()


@pytest.mark.parametrize("dry_run", [False, True])
def test_rename_file(tmp_path: Path, dry_run: bool) -> None:
    src = tmp_path / "old_name.txt"
    dst = tmp_path / "new_name.txt"
    src.write_text("content")
    FileOps(dry_run=dry_run).rename_file(src, dst)
    assert src.exists() is dry_run
    assert dst.exists() is not dry_run
    if not dry_run:
        assert dst.read_text() == "content"


@pytest.mark.parametrize(
    ("dry_run", "existing", "expected"),
    [(True, None, None), (False, None, "content"), (False, "original", "original")],
)
def test_write_text_if_absent(
    tmp_path: Path, dry_run: bool, existing: str | None, expected: str | None
) -> None:
    target = tmp_path / "file.txt"
    if existing is not None:
        target.write_text(existing)
    FileOps(dry_run=dry_run).write_text_if_absent(target, "content")
    assert (target.read_text() if target.exists() else None) == expected


@pytest.mark.parametrize(
    ("dry_run", "content", "remains"),
    [(False, None, False), (False, "file", True), (True, None, True)],
)
def test_remove_dir_if_empty(
    tmp_path: Path, dry_run: bool, content: str | None, remains: bool
) -> None:
    target = tmp_path / "dir"
    target.mkdir()
    if content is not None:
        (target / "file.txt").write_text(content)
    FileOps(dry_run=dry_run).remove_dir_if_empty(target)
    assert target.exists() is remains


@pytest.mark.parametrize("mode", ["hardlink", "copy"])
def test_transfer_modes_preserve_source(tmp_path: Path, mode: Literal["hardlink", "copy"]) -> None:
    source = tmp_path / "source.mkv"
    destination = tmp_path / "library" / "source.mkv"
    source.write_bytes(b"media")
    FileOps(dry_run=False, transfer_mode=mode).move_file(source, destination)
    assert source.exists()
    assert destination.read_bytes() == b"media"
    assert source.samefile(destination) is (mode == "hardlink")


def test_hardlink_dry_run_does_not_create(tmp_path: Path) -> None:
    source = tmp_path / "source.mkv"
    destination = tmp_path / "library" / "source.mkv"
    source.write_bytes(b"media")
    FileOps(dry_run=True, transfer_mode="hardlink").move_file(source, destination)
    assert not destination.exists()


def test_copy_space_check(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    source = tmp_path / "source.mkv"
    destination = tmp_path / "library" / "source.mkv"
    source.write_bytes(b"x" * 50)
    monkeypatch.setattr(
        "media_curator.fileops.shutil.disk_usage",
        lambda _path: SimpleNamespace(total=100, used=95, free=5),
    )
    with pytest.raises(OSError, match="disk space"):
        FileOps(dry_run=False, transfer_mode="copy").move_file(source, destination)
    assert source.exists()
    assert not destination.exists()

    monkeypatch.setattr(
        "media_curator.fileops.shutil.disk_usage",
        lambda _path: SimpleNamespace(total=1000, used=0, free=1000),
    )
    FileOps(dry_run=False, transfer_mode="copy").move_file(source, destination)
    assert destination.read_bytes() == b"x" * 50


def test_move_mode_does_not_check_free_space(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    source = tmp_path / "source.mkv"
    destination = tmp_path / "library" / "source.mkv"
    source.write_bytes(b"x" * 50)
    monkeypatch.setattr(
        "media_curator.fileops.shutil.disk_usage",
        lambda _path: SimpleNamespace(total=100, used=100, free=0),
    )
    FileOps(dry_run=False, transfer_mode="move").move_file(source, destination)
    assert destination.exists()
    assert not source.exists()


def test_atomic_write_text(tmp_path: Path) -> None:
    target = tmp_path / "nested" / "file.txt"
    atomic_write_text(target, "hello\n")
    assert target.read_text(encoding="utf-8") == "hello\n"
    assert [p.name for p in target.parent.iterdir()] == ["file.txt"]

    target.write_text("old", encoding="utf-8")
    atomic_write_text(target, "new")
    assert target.read_text(encoding="utf-8") == "new"
