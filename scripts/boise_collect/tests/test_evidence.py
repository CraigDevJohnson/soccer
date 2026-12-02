"""Read saved snapshot evidence with the limits used by each reader."""

import hashlib
import os
from pathlib import Path
import stat
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

from scripts.boise_collect.evidence import VerifiedEvidence, verify_evidence


class EvidenceTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        (self.root / "evidence").mkdir()

    def save(self, data):
        digest = hashlib.sha256(data).hexdigest()
        relative = f"evidence/{digest}.json"
        (self.root / relative).write_bytes(data)
        return relative, digest

    def test_document_and_byte_count_with_each_read_policy(self):
        raw = '{"name":"Boisé"}\n'.encode()
        relative, digest = self.save(raw)
        for limit in (None, len(raw), len(raw) + 1):
            with self.subTest(limit=limit):
                result = verify_evidence(self.root, relative, digest, max_bytes=limit)
                self.assertIsInstance(result, VerifiedEvidence)
                self.assertEqual(result.document, {"name": "Boisé"})
                self.assertEqual(result.byte_count, len(raw))
        self.assertEqual(verify_evidence(self.root, relative, digest, max_bytes=len(raw) - 1),
                         "size_limit_exceeded")

    def test_limit_applies_to_bytes_read_even_if_the_file_grew(self):
        raw = b'{"data":{}}'
        relative, digest = self.save(raw)
        before_growth = SimpleNamespace(st_mode=stat.S_IFREG, st_size=1)
        with patch("scripts.boise_collect.evidence.os.fstat", return_value=before_growth):
            result = verify_evidence(self.root, relative, digest, max_bytes=len(raw))
            self.assertEqual(result.document, {"data": {}})
            self.assertEqual(verify_evidence(self.root, relative, digest, max_bytes=5),
                             "size_limit_exceeded")

    def test_noncanonical_references_are_rejected(self):
        relative, digest = self.save(b"{}")
        for path, checksum in (("./" + relative, digest), (relative, digest.upper()),
                               ("evidence/short.json", "short")):
            with self.subTest(path=path):
                self.assertEqual(verify_evidence(self.root, path, checksum), "unexpected_evidence_path")

    def test_distinguishes_missing_and_damaged_bytes(self):
        relative, digest = self.save(b"{}")
        path = self.root / relative
        path.write_bytes(b"[]")
        self.assertEqual(verify_evidence(self.root, relative, digest), "hash_mismatch")
        path.unlink()
        self.assertEqual(verify_evidence(self.root, relative, digest), "missing_file")

    def test_symlinks_are_rejected_for_the_file_and_directory(self):
        relative, digest = self.save(b"{}")
        path = self.root / relative
        other = self.root / "other.json"
        path.rename(other)
        path.symlink_to(other)
        self.assertEqual(verify_evidence(self.root, relative, digest), "unsafe_evidence_path")
        path.unlink()
        other.rename(path)
        evidence = self.root / "evidence"
        elsewhere = self.root / "elsewhere"
        evidence.rename(elsewhere)
        evidence.symlink_to(elsewhere, target_is_directory=True)
        self.assertEqual(verify_evidence(self.root, relative, digest), "unsafe_evidence_path")

    def test_named_pipe_is_not_read(self):
        relative, digest = self.save(b"{}")
        path = self.root / relative
        path.unlink()
        os.mkfifo(path)
        self.assertEqual(verify_evidence(self.root, relative, digest), "unreadable_file")

    def test_invalid_json_and_wrong_document_type_have_distinct_reasons(self):
        for data, reason in ((b"{", "invalid_json"), (b"\xff", "invalid_json"),
                             (b'{"n": NaN}', "invalid_json"), (b'{"n": 1e400}', "invalid_json"),
                             (b"[" * (sys.getrecursionlimit() + 10), "invalid_json"),
                             (b"[]", "invalid_document"), (b"null", "invalid_document")):
            with self.subTest(reason=reason, size=len(data)):
                relative, digest = self.save(data)
                self.assertEqual(verify_evidence(self.root, relative, digest), reason)
