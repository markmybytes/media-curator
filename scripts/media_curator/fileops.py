"""File operations with dry-run support and atomic write helpers."""

from __future__ import annotations

import os
import shutil
import tempfile
import time
from collections.abc import Callable
from pathlib import Path
from typing import Literal


def atomic_write_bytes(path: Path, data: bytes) -> None:
    """Write bytes via temp file, fsync and os.replace, retrying Windows replace locks."""
    target = Path(path)
    target.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(dir=target.parent, prefix=f".{target.name}.", suffix=".tmp")
    try:
        with os.fdopen(fd, "wb") as handle:
            handle.write(data)
            handle.flush()
            os.fsync(handle.fileno())
        for attempt in range(5):
            try:
                os.replace(tmp_name, target)
                break
            except PermissionError:
                if attempt == 4:
                    raise
                time.sleep(0.02)
    except BaseException:
        Path(tmp_name).unlink(missing_ok=True)
        raise


def atomic_write_text(path: Path, content: str) -> None:
    """Write UTF-8 text atomically."""
    atomic_write_bytes(path, content.encode("utf-8"))


class FileOps:
    """File operations with dry-run support; tracks ensured directories."""

    def __init__(
        self,
        dry_run: bool,
        *,
        transfer_mode: Literal["move", "hardlink", "copy"] = "move",
        logger: Callable[[str], None] | None = None,
    ) -> None:
        if transfer_mode not in {"move", "hardlink", "copy"}:
            raise ValueError(f"Unsupported transfer mode: {transfer_mode}")
        self.dry = dry_run
        self.transfer_mode = transfer_mode
        self._log = logger or print
        self._ensured: set[Path] = set()
        self._test_logs: list[str] = []

    def _norm(self, p: Path) -> Path:
        try:
            return p.resolve()
        except OSError:
            return p.absolute()

    def ensure_dir(self, p: Path) -> None:
        """Create directory if missing, logging the plan in dry-run mode."""
        n = self._norm(p)
        if n in self._ensured:
            return
        if n.exists():
            self._ensured.add(n)
            return
        self._log(f"[MKDIR] {n}")
        if not self.dry:
            n.mkdir(parents=True, exist_ok=True)
        self._ensured.add(n)

    def ensure_parent(self, p: Path) -> None:
        """Create the parent directory of ``p``."""
        self.ensure_dir(self._norm(p).parent)

    def move_file(self, src: Path, dst: Path) -> None:
        """Place a file at the destination using the configured transfer mode."""
        source, destination = self._norm(src), self._norm(dst)
        if source == destination:
            self._log(f"[SKIP] Already at dest: {src}")
            return
        self.ensure_parent(destination)
        if destination.exists():
            self._log(f"[SKIP] Exists: {dst}")
            return

        match self.transfer_mode:
            case "hardlink":
                self._log(f"[HARDLINK] {src} -> {dst}")
                if not self.dry:
                    os.link(source, destination)
            case "copy":
                needed = source.stat().st_size
                anchor = destination.parent
                while not anchor.exists() and anchor.parent != anchor:
                    anchor = anchor.parent
                free = shutil.disk_usage(anchor).free
                if free < needed:
                    raise OSError(
                        f"Insufficient disk space for copy {src} -> {dst}: "
                        f"need {needed} bytes, {free} free"
                    )
                self._log(f"[COPY] {src} -> {dst}")
                if not self.dry:
                    shutil.copy2(source, destination)
                    if destination.stat().st_size != source.stat().st_size:
                        destination.unlink(missing_ok=True)
                        raise OSError(f"Copy size mismatch: {src} -> {dst}")
            case _:
                self._log(f"[MOVE] {src} -> {dst}")
                if not self.dry:
                    shutil.move(str(source), str(destination))

    def rename_file(self, src: Path, dst: Path) -> None:
        """Rename a file, skipping an existing destination."""
        s, d = self._norm(src), self._norm(dst)
        if s == d:
            return
        self.ensure_parent(d)
        if d.exists():
            self._log(f"[SKIP] Exists: {dst}")
            return
        self._log(f"[RENAME] {src.name} -> {dst.name}")
        if not self.dry:
            src.rename(dst)

    def remove_file(self, path: Path, label: str = "[REMOVE]") -> None:
        """Remove a file if it exists."""
        p = self._norm(path)
        if not p.exists():
            self._log(f"[SKIP] Not found: {path}")
            return
        self._log(f"{label} {path}")
        if not self.dry:
            p.unlink()

    def write_text_if_absent(self, path: Path, content: str, label: str = "[WRITE]") -> None:
        """Write text content to a file only if it does not exist."""
        self.ensure_parent(path)
        if path.exists():
            self._log(f"[SKIP] Exists: {path}")
            return
        self._log(f"{label} {path}")
        if not self.dry:
            path.write_text(content, encoding="utf-8")

    def remove_dir_if_empty(self, dir_path: Path) -> None:
        """Remove a directory only when it is empty."""
        try:
            next(dir_path.iterdir())
        except StopIteration:
            n = self._norm(dir_path)
            self._log(f"[RMDIR] {n}")
            if not self.dry:
                n.rmdir()
            if n in self._ensured:
                self._ensured.remove(n)
        except PermissionError:
            return

    def move_tree_merge(self, src_dir: Path, dst_dir: Path) -> None:
        """Move an entire directory tree, merging with the destination."""
        self.ensure_dir(dst_dir)
        for root, dirs, files in os.walk(src_dir):
            rel = Path(root).relative_to(src_dir)
            for d in dirs:
                self.ensure_dir(dst_dir / rel / d)
            for f in files:
                self.move_file(Path(root) / f, dst_dir / rel / f)
        self.remove_dir_if_empty(src_dir)

    def move_dir_contents_to(self, src_dir: Path, dst_dir: Path) -> None:
        """Move all contents of a source directory to the destination."""
        self.ensure_dir(dst_dir)
        for e in src_dir.iterdir():
            t = dst_dir / e.name
            if e.is_dir():
                self.move_tree_merge(e, t)
            else:
                self.move_file(e, t)
        self.remove_dir_if_empty(src_dir)

    def move_dir_atomic(self, src_dir: Path, dst_dir: Path) -> None:
        """Move a directory, merging when the destination already exists."""
        s, d = self._norm(src_dir), self._norm(dst_dir)
        if s == d:
            self._log(f"[SKIP] Already at dest: {src_dir}")
            return
        if not d.exists():
            self.ensure_parent(d)
            self._log(f"[MOVE-DIR] {src_dir} -> {dst_dir}")
            if not self.dry:
                shutil.move(str(src_dir), str(dst_dir))
            self._ensured.add(d)
            return
        self._log(f"[MERGE-DIR] {src_dir} -> {dst_dir}")
        self.move_tree_merge(src_dir, dst_dir)
