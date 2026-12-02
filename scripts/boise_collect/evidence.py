"""Verify one content-addressed snapshot file without interpreting its source kind."""

from dataclasses import dataclass
import errno
import hashlib
import json
import math
import os
from pathlib import Path
import re
import stat


@dataclass(frozen=True)
class VerifiedEvidence:
    document: dict
    byte_count: int


def decode_archive_json(raw: bytes):
    """Read saved JSON using the finite numbers the archive can write and serve."""
    def finite_number(text):
        value = float(text)
        if not math.isfinite(value):
            raise ValueError("archive JSON contains a non-finite number")
        return value

    return json.loads(raw, parse_float=finite_number, parse_constant=finite_number)


def verify_evidence(root: Path, relative_path: str, expected_sha256: str, *,
                    max_bytes: int | None = None) -> VerifiedEvidence | str:
    """Return the saved object and its byte count, or the reason it could not be verified."""
    if not isinstance(expected_sha256, str) or not re.fullmatch(r"[0-9a-f]{64}", expected_sha256):
        return "unexpected_evidence_path"
    filename = expected_sha256 + ".json"
    if relative_path != "evidence/" + filename:
        return "unexpected_evidence_path"

    try:
        directory = os.open(root / "evidence", os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
        try:
            # Resolve the member inside the opened directory, even if the path changes.
            def open_member(name, flags):
                return os.open(name, flags | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=directory)

            with open(filename, "rb", opener=open_member) as stream:
                info = os.fstat(stream.fileno())
                if not stat.S_ISREG(info.st_mode):
                    return "unreadable_file"
                if max_bytes is None:
                    raw = stream.read()
                else:
                    if info.st_size > max_bytes:
                        return "size_limit_exceeded"
                    # Size the usual allocation to the file. If it grew since fstat,
                    # finish the same read without exceeding the caller's budget.
                    raw = stream.read(info.st_size + 1)
                    if len(raw) > info.st_size:
                        raw += stream.read(max_bytes + 1 - len(raw))
                    if len(raw) > max_bytes:
                        return "size_limit_exceeded"
        finally:
            os.close(directory)
    except FileNotFoundError:
        return "missing_file"
    except OSError as exc:
        if exc.errno in (errno.ELOOP, errno.ENOTDIR):
            return "unsafe_evidence_path"
        return "unreadable_file"

    if hashlib.sha256(raw).hexdigest() != expected_sha256:
        return "hash_mismatch"
    try:
        document = decode_archive_json(raw)
    except (ValueError, RecursionError):
        return "invalid_json"
    if not isinstance(document, dict):
        return "invalid_document"
    return VerifiedEvidence(document, len(raw))
