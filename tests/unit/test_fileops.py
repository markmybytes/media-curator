"""Unit tests for FileOps and atomic write helpers."""

from __future__ import annotations

from pathlib import Path
from types import SimpleNamespace

import pytest

from media_curator.fileops import FileOps, atomic_write_text


class TestFileOpsEnsureDir:
    def test_creates_directory(self, tmp_path: Path, file_ops_real: FileOps) -> None:
        new_dir = tmp_path / "test_dir"
        file_ops_real.ensure_dir(new_dir)
        assert new_dir.is_dir()

    def test_creates_nested_directories(self, tmp_path: Path, file_ops_real: FileOps) -> None:
        nested_dir = tmp_path / "a" / "b" / "c"
        file_ops_real.ensure_dir(nested_dir)
        assert nested_dir.is_dir()

    def test_dry_run_no_creation(self, tmp_path: Path, file_ops_dry: FileOps) -> None:
        new_dir = tmp_path / "test_dir"
        file_ops_dry.ensure_dir(new_dir)
        assert not new_dir.exists()

    def test_idempotent(self, tmp_path: Path, file_ops_real: FileOps) -> None:
        new_dir = tmp_path / "test_dir"
        file_ops_real.ensure_dir(new_dir)
        file_ops_real.ensure_dir(new_dir)
        assert new_dir.is_dir()


class TestFileOpsMoveFile:
    def test_moves_file(self, tmp_path: Path, file_ops_real: FileOps) -> None:
        src = tmp_path / "source.txt"
        dst = tmp_path / "dest.txt"
        src.write_text("content")

        file_ops_real.move_file(src, dst)

        assert not src.exists()
        assert dst.read_text() == "content"

    def test_creates_parent_dir(self, tmp_path: Path, file_ops_real: FileOps) -> None:
        src = tmp_path / "source.txt"
        dst = tmp_path / "subdir" / "dest.txt"
        src.write_text("content")

        file_ops_real.move_file(src, dst)

        assert dst.exists()

    def test_dry_run_no_move(self, tmp_path: Path, file_ops_dry: FileOps) -> None:
        src = tmp_path / "source.txt"
        dst = tmp_path / "dest.txt"
        src.write_text("content")

        file_ops_dry.move_file(src, dst)

        assert src.exists()
        assert not dst.exists()

    def test_skip_if_dest_exists(self, tmp_path: Path, file_ops_real: FileOps) -> None:
        src = tmp_path / "source.txt"
        dst = tmp_path / "dest.txt"
        src.write_text("source content")
        dst.write_text("dest content")

        file_ops_real.move_file(src, dst)

        assert src.exists()
        assert dst.read_text() == "dest content"

    def test_skip_if_same_path(self, tmp_path: Path, file_ops_real: FileOps) -> None:
        src = tmp_path / "file.txt"
        src.write_text("content")

        file_ops_real.move_file(src, src)

        assert src.exists()


class TestFileOpsRenameFile:
    def test_renames_file(self, tmp_path: Path, file_ops_real: FileOps) -> None:
        src = tmp_path / "old_name.txt"
        dst = tmp_path / "new_name.txt"
        src.write_text("content")

        file_ops_real.rename_file(src, dst)

        assert not src.exists()
        assert dst.read_text() == "content"

    def test_dry_run_no_rename(self, tmp_path: Path, file_ops_dry: FileOps) -> None:
        src = tmp_path / "old_name.txt"
        dst = tmp_path / "new_name.txt"
        src.write_text("content")

        file_ops_dry.rename_file(src, dst)

        assert src.exists()
        assert not dst.exists()


class TestFileOpsWriteTextIfAbsent:
    def test_writes_new_file(self, tmp_path: Path, file_ops_real: FileOps) -> None:
        file = tmp_path / "new_file.txt"

        file_ops_real.write_text_if_absent(file, "content")

        assert file.read_text() == "content"

    def test_skips_existing_file(self, tmp_path: Path, file_ops_real: FileOps) -> None:
        file = tmp_path / "existing.txt"
        file.write_text("original")

        file_ops_real.write_text_if_absent(file, "new content")

        assert file.read_text() == "original"

    def test_dry_run_no_write(self, tmp_path: Path, file_ops_dry: FileOps) -> None:
        file = tmp_path / "new_file.txt"

        file_ops_dry.write_text_if_absent(file, "content")

        assert not file.exists()


class TestFileOpsRemoveDirIfEmpty:
    def test_removes_empty_dir(self, tmp_path: Path, file_ops_real: FileOps) -> None:
        empty_dir = tmp_path / "empty"
        empty_dir.mkdir()

        file_ops_real.remove_dir_if_empty(empty_dir)

        assert not empty_dir.exists()

    def test_keeps_non_empty_dir(self, tmp_path: Path, file_ops_real: FileOps) -> None:
        dir_with_file = tmp_path / "not_empty"
        dir_with_file.mkdir()
        (dir_with_file / "file.txt").touch()

        file_ops_real.remove_dir_if_empty(dir_with_file)

        assert dir_with_file.exists()

    def test_dry_run_no_remove(self, tmp_path: Path, file_ops_dry: FileOps) -> None:
        empty_dir = tmp_path / "empty"
        empty_dir.mkdir()

        file_ops_dry.remove_dir_if_empty(empty_dir)

        assert empty_dir.exists()


class TestFileOpsTransferModes:
    def test_hardlink_preserves_source(self, tmp_path: Path) -> None:
        source = tmp_path / "source.mkv"
        destination = tmp_path / "library" / "source.mkv"
        source.write_bytes(b"media")

        FileOps(dry_run=False, transfer_mode="hardlink").move_file(source, destination)

        assert source.exists()
        assert source.samefile(destination)

    def test_copy_preserves_source(self, tmp_path: Path) -> None:
        source = tmp_path / "source.mkv"
        destination = tmp_path / "library" / "source.mkv"
        source.write_bytes(b"media")

        FileOps(dry_run=False, transfer_mode="copy").move_file(source, destination)

        assert source.exists()
        assert destination.read_bytes() == b"media"
        assert not source.samefile(destination)

    def test_hardlink_dry_run_does_not_create(self, tmp_path: Path) -> None:
        source = tmp_path / "source.mkv"
        destination = tmp_path / "library" / "source.mkv"
        source.write_bytes(b"media")

        FileOps(dry_run=True, transfer_mode="hardlink").move_file(source, destination)

        assert not destination.exists()


class TestFileOpsCopySpaceCheck:
    def test_copy_raises_when_free_space_below_file_size(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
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

    def test_copy_succeeds_when_space_is_enough(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        source = tmp_path / "source.mkv"
        destination = tmp_path / "library" / "source.mkv"
        source.write_bytes(b"x" * 50)
        monkeypatch.setattr(
            "media_curator.fileops.shutil.disk_usage",
            lambda _path: SimpleNamespace(total=1000, used=0, free=1000),
        )

        FileOps(dry_run=False, transfer_mode="copy").move_file(source, destination)

        assert destination.read_bytes() == b"x" * 50

    def test_move_mode_does_not_check_free_space(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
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


class TestAtomicWriteText:
    def test_writes_text_and_leaves_no_temp_files(self, tmp_path: Path) -> None:
        target = tmp_path / "nested" / "file.txt"

        atomic_write_text(target, "hello\n")

        assert target.read_text(encoding="utf-8") == "hello\n"
        assert [p.name for p in target.parent.iterdir()] == ["file.txt"]

    def test_overwrites_existing_file(self, tmp_path: Path) -> None:
        target = tmp_path / "file.txt"
        target.write_text("old", encoding="utf-8")

        atomic_write_text(target, "new")

        assert target.read_text(encoding="utf-8") == "new"
