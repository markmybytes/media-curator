"""Command-line entry point (scaffold; command table lands in P5)."""

from __future__ import annotations

import argparse
from collections.abc import Sequence

from media_curator import __version__

type CLIArgs = Sequence[str] | None


def build_parser() -> argparse.ArgumentParser:
    """Build the command-line parser."""
    parser = argparse.ArgumentParser(
        prog="media-curator",
        description="Deterministic media organization worker",
        allow_abbrev=False,
    )
    parser.add_argument(
        "--version", action="version", version=__version__, help="Show the version and exit"
    )
    return parser


def main(argv: CLIArgs = None) -> int:
    """Run the command-line interface."""
    parser = build_parser()
    parser.parse_args(argv)
    parser.print_help()
    return 0
