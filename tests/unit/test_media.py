"""Unit tests for media file type detection and extension classification."""

from __future__ import annotations

from pathlib import Path

from media_curator.media import (
    MediaRole,
    classify_extension,
    is_audio,
    is_subtitle,
    is_subtitle_candidate,
    is_video,
)


class TestIsVideo:
    def test_video_extensions(self) -> None:
        for name in ("movie.mkv", "movie.mp4", "movie.avi", "movie.mov", "movie.ts"):
            assert is_video(Path(name)) is True

    def test_case_insensitive(self) -> None:
        assert is_video(Path("movie.MKV")) is True

    def test_non_video(self) -> None:
        assert is_video(Path("audio.mp3")) is False
        assert is_video(Path("document.txt")) is False


class TestIsAudio:
    def test_audio_extensions(self) -> None:
        for name in ("track.mka", "track.aac", "track.flac", "track.mp3", "track.ogg"):
            assert is_audio(Path(name)) is True

    def test_non_audio(self) -> None:
        assert is_audio(Path("video.mkv")) is False


class TestIsSubtitle:
    def test_subtitle_extensions(self) -> None:
        for name in ("sub.ass", "sub.ssa", "sub.sup", "sub.srt"):
            assert is_subtitle(Path(name)) is True

    def test_case_insensitive(self) -> None:
        assert is_subtitle(Path("sub.ASS")) is True

    def test_non_subtitle(self) -> None:
        assert is_subtitle(Path("video.mkv")) is False

    def test_vobsub_half_is_candidate(self) -> None:
        assert is_subtitle_candidate(Path("sub.idx")) is True
        assert is_subtitle_candidate(Path("sub.sub")) is True
        assert is_subtitle_candidate(Path("video.mkv")) is False


class TestClassifyExtension:
    def test_known_extension_fast_path(self, tmp_path: Path) -> None:
        video = tmp_path / "episode.mkv"
        video.touch()

        classification = classify_extension(video)

        assert classification.role is MediaRole.VIDEO
        assert classification.method == "extension"

    def test_unknown_extension_stays_unknown(self, tmp_path: Path) -> None:
        candidate = tmp_path / "episode.bin"
        candidate.touch()

        assert classify_extension(candidate).role is MediaRole.UNKNOWN
