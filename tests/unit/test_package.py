"""Package entry-point smoke tests."""

from __future__ import annotations

from media_curator import __version__
from media_curator.cli import build_parser


def test_parser_builds_with_program_name() -> None:
    assert build_parser().prog == "media-curator"


def test_version_is_declared() -> None:
    assert __version__ == "0.2.0"
