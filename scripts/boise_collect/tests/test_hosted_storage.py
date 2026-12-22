import base64
from contextlib import closing, redirect_stdout
import hashlib
import io
from itertools import product
import json
from pathlib import Path
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

from scripts.boise_collect.collector import ORIGIN
from scripts.boise_collect.hosted import ACTIVE, WORKER, run
from scripts.boise_collect.hosted_storage import Conflict, Generations, S3Objects, encode
from scripts.boise_collect.store import Store
from scripts.boise_collect.tests.test_collector import (
    DAY, Client, Clock, day_body, division_body, response,
)


class ClientError(Exception):
    def __init__(self, code, status):
        super().__init__(code)
        self.response = {"Error": {"Code": code}, "ResponseMetadata": {"HTTPStatusCode": status}}


class Body(io.BytesIO):
    def iter_chunks(self, chunk_size):
        while chunk := self.read(min(chunk_size, 1024)):
            yield chunk


def etag(data):
    return f'"fixture-{hashlib.sha256(data).hexdigest()}"'


class FakeS3:
    def __init__(self):
        self.stored = {}
        self.puts = []
        self.conflict = ("PreconditionFailed", 412)

    def get_object(self, *, Bucket, Key):
        if Key not in self.stored:
            raise ClientError("NoSuchKey", 404)
        data = self.stored[Key]
        return {"Body": Body(data), "ContentLength": len(data), "ETag": etag(data)}

    def put_object(self, *, Bucket, Key, Body, ContentType=None, **options):
        self.puts.append((Key, options))
        if options.get("IfNoneMatch") == "*" and Key in self.stored:
            raise ClientError(*self.conflict)
        if "IfMatch" in options:
            if Key not in self.stored:
                raise ClientError("NoSuchKey", 404)
            if options["IfMatch"] != etag(self.stored[Key]):
                raise ClientError(*self.conflict)
        data = Body if isinstance(Body, bytes) else Body.read()
        self.stored[Key] = data
        return {"ETag": etag(data)}


class StorageCase(unittest.TestCase):
    def setUp(self):
        exceptions = SimpleNamespace(ClientError=ClientError)
        self.enterContext(patch.dict(sys.modules, {"botocore.exceptions": exceptions}))
        self.root = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.s3 = FakeS3()
        self.objects = S3Objects(self.s3, "archive")


class ConditionalWriteTests(StorageCase):
    def test_create_and_stale_replace_cannot_overwrite_the_winner(self):
        conflicts = [("ConditionalRequestConflict", 409), ("409", 409),
                     ("PreconditionFailed", 412), ("412", 412)]
        for key in (WORKER, ACTIVE):
            first = self.objects.write(key, {"revision": 1})
            self.assertEqual(self.s3.puts[-1], (key, {"IfNoneMatch": "*"}))
            _, observed = self.objects.read(key)
            self.assertEqual(observed, first)
            winner = self.objects.write(key, {"revision": 2}, observed)
            self.assertEqual(self.s3.puts[-1], (key, {"IfMatch": observed}))

            attempts = [(None, {"IfNoneMatch": "*"}), (observed, {"IfMatch": observed})]
            for error, (previous, condition) in product(conflicts, attempts):
                with self.subTest(key=key, error=error, previous=previous):
                    self.s3.conflict = error
                    before = len(self.s3.puts)
                    with self.assertRaises(Conflict):
                        self.objects.write(key, {"revision": 3}, previous)
                    self.assertEqual(self.s3.puts[before:], [(key, condition)])
                    self.assertEqual(self.objects.read(key), ({"revision": 2}, winner))

    def test_service_errors_propagate_even_if_matching_content_exists(self):
        path = self.root / "archive.tar.gz"
        key = "generations/example/archive.tar.gz"
        path.write_bytes(b"archive")
        self.objects.publish_file(key, path)
        for code, status in (("AccessDenied", 403), ("SlowDown", 503)):
            error = ClientError(code, status)
            with self.subTest(code=code), patch.object(self.s3, "put_object", side_effect=error):
                with self.assertRaises(ClientError) as caught:
                    self.objects.write(WORKER, {"status": "idle"})
                self.assertIs(caught.exception, error)
                with self.assertRaises(ClientError) as caught:
                    self.objects.publish_file(key, path)
                self.assertIs(caught.exception, error)
            with self.subTest(readback=code), patch.object(self.s3, "get_object", side_effect=error):
                with self.assertRaises(ClientError) as caught:
                    self.objects.publish_file(key, path)
                self.assertIs(caught.exception, error)

    def test_readback_checks_length_and_digest_on_first_upload_and_reuse(self):
        path = self.root / "archive.tar.gz"
        path.write_bytes(b"abc")
        failures = [("wrong-length", b"abc", 4), ("short", b"ab", 3), ("altered", b"abd", 3)]
        for (name, data, length), existing in product(failures, (False, True)):
            with self.subTest(name=name, existing=existing):
                key = f"generations/{name}-{existing}/archive.tar.gz"
                if existing:
                    self.s3.stored[key] = b"abc"
                reply = {"Body": Body(data), "ContentLength": length}
                with patch.object(self.s3, "get_object", return_value=reply), self.assertRaises(ValueError):
                    self.objects.publish_file(key, path)
                self.assertEqual(self.s3.stored[key], b"abc")


class WorkerStorageTests(StorageCase):
    release = "a" * 40
    refresh = {"operation": "refresh", "through": DAY, "days": 1, "budget": 5}

    def setUp(self):
        super().setUp()
        source = self.root / "baseline"
        Store(source, ORIGIN).close()
        (source / "collector.lock").touch()
        base = Generations(self.objects, self.root, self.release).publish(source, 1)
        self.objects.write(ACTIVE, {"generation": base})
        self.objects.write("settings/collection.json", {"mode": "manual"})
        self.initial = self.objects.read(ACTIVE)
        self.s3.puts.clear()

        self.clock = Clock()
        day = day_body()
        day["data"]["1"][0]["game"]["result"] = "3 - 1"
        self.league = Client(self.clock, [
            response([]), response(day), response(division_body()), response(division_body(12)),
        ])
        self.league.base_url = ORIGIN

    def invoke(self, event=None):
        with tempfile.TemporaryDirectory(dir=self.root) as folder, redirect_stdout(io.StringIO()):
            objects = S3Objects(self.s3, "archive")
            generations = Generations(objects, folder, self.release)
            return run(event or {"operation": "resume"}, objects, generations, self.league,
                       lambda: 900, self.clock.time, self.clock.sleep)

    def lose_reply(self, matches):
        put = self.s3.put_object

        def commit(**request):
            reply = put(**request)
            key = request["Key"]
            if matches(key, self.s3.stored[key]):
                raise ConnectionError(key)
            return reply

        with patch.object(self.s3, "put_object", commit), self.assertRaises(ConnectionError) as lost:
            self.invoke(self.refresh)
        self.clock.sleep(60)
        return lost.exception.args[0]

    def assert_replayed_once(self, *, interrupted=False):
        done = self.invoke()
        requests = [("catalog", "upcoming"), ("day", DAY), ("division", "11"), ("division", "12")]
        attempts = [(kind, key, "success") for kind, key in requests]
        if interrupted:
            attempts.insert(1, ("day", DAY, "interrupted"))
        self.assertEqual((done["status"], done["spent"]), ("completed", len(attempts)))
        self.assertEqual(self.invoke(self.refresh), done)
        self.assertEqual([(kind, key) for kind, key, _ in self.league.calls], requests)
        self.assertEqual(self.objects.read(ACTIVE)[0], {"generation": done["generation"]})
        journal = [key for key in self.s3.stored if key.startswith("journal/")]
        self.assertEqual(len(journal), len(attempts))
        for key, options in self.s3.puts:
            if key in journal:
                self.assertEqual(options, {"IfNoneMatch": "*"})
            if key.startswith("generations/"):
                digest = hashlib.sha256(self.s3.stored[key]).digest()
                checksum = base64.b64encode(digest).decode()
                self.assertEqual(options, {"IfNoneMatch": "*", "ChecksumSHA256": checksum})

        reader = Generations(self.objects, self.root / "readback", self.release)
        restored = reader.restore(done["generation"])
        with closing(Store(restored.dataset, ORIGIN)) as store:
            rows = store.conn.execute("SELECT kind, key, outcome FROM attempts ORDER BY id")
            self.assertEqual(list(map(tuple, rows)), attempts)
            rows = store.conn.execute("SELECT kind, key FROM snapshots ORDER BY attempt_id")
            self.assertEqual(list(map(tuple, rows)), requests)
            rows = store.conn.execute("""
                SELECT s.kind, s.key, o.game_id, json_extract(o.data_json, '$.result')
                FROM game_observations o JOIN snapshots s ON s.id = o.snapshot_id ORDER BY s.attempt_id
            """)
            self.assertEqual(list(map(tuple, rows)), [
                ("day", DAY, "101", "3 - 1"),
                ("division", "11", "101", "0 - 0"),
                ("division", "12", "101", "0 - 0"),
            ])

    def test_lost_journal_reply_preserves_the_accepted_game(self):
        def day_result(key, data):
            return key.startswith("journal/") and json.loads(data)["kind"] == "day"

        key = self.lose_reply(day_result)
        accepted = self.objects.read(key)
        self.assertEqual(accepted[0]["outcome"], "success")
        self.s3.conflict = ("ConditionalRequestConflict", 409)
        self.assert_replayed_once()
        self.assertEqual(self.objects.read(key), accepted)

    def test_lost_reservation_reply_keeps_one_interrupted_charge(self):
        def reserving_day(key, data):
            return key == WORKER and (json.loads(data).get("pending") or {}).get("kind") == "day"

        self.lose_reply(reserving_day)
        self.assertEqual(len(self.league.calls), 1)
        self.assertEqual(self.invoke()["status"], "interrupted")
        self.assert_replayed_once(interrupted=True)

    def test_lost_manifest_reply_reuses_both_files(self):
        manifest = self.lose_reply(lambda key, data: key.endswith("/manifest.json"))
        self.assertEqual(self.objects.read(ACTIVE), self.initial)
        self.s3.conflict = ("ConditionalRequestConflict", 409)
        self.assert_replayed_once()
        active, _ = self.objects.read(ACTIVE)
        self.assertEqual(manifest, f"generations/{active['generation']}/manifest.json")

    def test_lost_pointer_reply_does_not_publish_twice(self):
        self.lose_reply(lambda key, data: key == ACTIVE)
        self.assert_replayed_once()
        writes = [options for key, options in self.s3.puts if key == ACTIVE]
        self.assertEqual(writes, [{"IfMatch": self.initial[1]}])

    def assert_corruption_blocks_publication(self, name):
        key = self.lose_reply(lambda k, data: k.endswith("/" + name))
        data = self.s3.stored[key]
        for bad in (data[:-1], data[:-1] + bytes([data[-1] ^ 1])):
            with self.subTest(length=len(bad)):
                self.s3.stored[key] = bad
                with self.assertRaises(ValueError):
                    self.invoke()
                self.assertEqual(self.objects.read(ACTIVE), self.initial)
                self.assertEqual(self.s3.stored[key], bad)
                self.assertEqual(len(self.league.calls), 4)

    def test_corrupt_archive_leaves_previous_generation_active(self):
        self.assert_corruption_blocks_publication("archive.tar.gz")

    def test_corrupt_manifest_leaves_previous_generation_active(self):
        self.s3.conflict = ("ConditionalRequestConflict", 409)
        self.assert_corruption_blocks_publication("manifest.json")

    def assert_competing_write_survives(self, key, newer):
        put = self.s3.put_object

        def race(**request):
            if request["Key"] == key and key in self.s3.stored:
                self.s3.stored[key] = encode(newer)
            return put(**request)

        with patch.object(self.s3, "put_object", race), self.assertRaises(Conflict):
            self.invoke(self.refresh)
        self.assertEqual(self.objects.read(key)[0], newer)

    def test_stale_checkpoint_stops_before_the_first_request(self):
        self.assert_competing_write_survives(WORKER, {"version": 1, "status": "idle", "writer": "other"})
        self.assertEqual(self.league.calls, [])
        self.assertEqual(self.objects.read(ACTIVE), self.initial)

    def test_stale_pointer_cannot_replace_a_concurrent_publication(self):
        newer = {"generation": "b" * 64}
        self.assert_competing_write_survives(ACTIVE, newer)
        with self.assertRaises(Conflict):
            self.invoke()
        self.assertEqual(self.objects.read(ACTIVE)[0], newer)
        self.assertEqual(len(self.league.calls), 4)


if __name__ == "__main__":
    unittest.main()
