from contextlib import closing, redirect_stdout
import copy
from datetime import date, timedelta
import io
import json
import os
from pathlib import Path
import resource
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

from scripts.boise_collect import hosted
from scripts.boise_collect.collector import ORIGIN, Response, request_path
from scripts.boise_collect.http_client import HTTPClient
from scripts.boise_collect.hosted import ACTIVE, WORKER, Conflict, Generations, run, scope
from scripts.boise_collect.publication import export_generation, restore_generation
from scripts.boise_collect.report import write_report
from scripts.boise_collect.store import Store
from scripts.boise_collect.tests.test_archive_refresh import empty_division
from scripts.boise_collect.tests.test_collector import DAY, FixtureServer, response
from scripts.boise_collect.tests.test_hosted_storage import ClientError, FakeS3


def fake_sdk(s3):
    return {
        "boto3": SimpleNamespace(client=lambda service, **kwargs: s3),
        "botocore.config": SimpleNamespace(Config=dict),
        "botocore.exceptions": SimpleNamespace(ClientError=ClientError),
    }


class Objects:
    def __init__(self):
        self.data = {}
        self.files = {}
        self.sequence = 0
        self.after_write = None
        self.setting = "manual"
        self.download_count = 0
        self.lose_bundle_ack = False

    def mode(self):
        return self.setting

    def read(self, key):
        return copy.deepcopy(self.data[key])

    def status(self, key):
        return self.read(key)[0] if key in self.data else {"status": "idle"}

    def write(self, key, value, previous=None):
        old = self.data.get(key, (None, None))[1]
        if previous != old:
            raise Conflict
        self.sequence += 1
        version = str(self.sequence)
        self.data[key] = (copy.deepcopy(value), version)
        if self.after_write and self.after_write(key, value):
            self.after_write = None
            raise RuntimeError("lost response to committed write")
        return version

    def download(self, key, path, limit=None, *, exact=False):
        self.download_count += 1
        data = self.files[key]
        if limit is not None and (len(data) > limit or (exact and len(data) != limit)):
            raise ValueError("out of bounds")
        path.write_bytes(data)

    def publish_file(self, key, path):
        data = path.read_bytes()
        if self.files.setdefault(key, data) != data:
            raise ValueError("generation collision")
        if self.lose_bundle_ack and key.endswith("/archive.tar.gz"):
            self.lose_bundle_ack = False
            raise RuntimeError("lost bundle receipt")


class HostedCase(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.objects = Objects()
        self.now = 1_800_000_000.0
        self.base_clock = self.now
        self.events = []
        self.times = []
        self.jobs = 0
        self.responses = []
        self.release = "a" * 40
        self.source = self.root / "baseline"
        Store(self.source, ORIGIN).close()
        (self.source / "collector.lock").touch()
        write_report(self.source, self.source / "reports", now=1)
        self.admit = {"operation": "refresh", "through": DAY, "days": 1, "budget": 2}
        self.seed()

    def seed(self):
        manifest = export_generation(self.source, self.root / "initial-generations", self.release)
        self.initial = manifest.parent.name
        for name in ("manifest.json", "archive.tar.gz"):
            self.objects.publish_file(f"generations/{self.initial}/{name}", manifest.parent / name)
        old = self.objects.data.get(ACTIVE, (None, None))[1]
        self.objects.write(ACTIVE, {"generation": self.initial}, old)

    def advance(self, seconds):
        self.now += seconds

    def get(self, kind, key):
        self.events.append((kind, key))
        self.times.append(self.now)
        response = self.responses.pop(0)
        if isinstance(response, Exception):
            raise response
        return response

    base_url = ORIGIN

    def invoke(self, event=None, remaining=lambda: 900, client=None):
        self.jobs += 1
        path = self.root / f"invocation-{self.jobs}"
        path.mkdir()
        return run(self.admit if event is None else event, self.objects,
                   Generations(self.objects, path, self.release), client or self, remaining,
                   lambda: self.now, self.advance)

    def empty_responses(self):
        # The day API returns the list of games at Boise. The catalog returns
        # the list of upcoming divisions.
        self.responses.extend([Response(200, b"[]"), Response(200, b'{"data":{}}')])

    def replayed_database(self):
        target = self.root / f"readback-{self.jobs}"
        target.mkdir()
        generation = self.objects.read(ACTIVE)[0]["generation"]
        manifest = target / "manifest.json"
        for name in ("manifest.json", "archive.tar.gz"):
            self.objects.download(f"generations/{generation}/{name}", target / name)
        restore_generation(manifest, target / "data")
        return Store(target / "data", ORIGIN)


class HostedTests(HostedCase):
    def test_reserve_budget_replay_extension_and_duplicate_occurrence(self):
        self.empty_responses()
        first = {**self.admit, "budget": 1}
        self.assertEqual(self.invoke(first)["status"], "paused_budget")
        self.assertEqual(self.invoke({"operation": "resume"})["spent"], 1)
        extension = {"operation": "resume", "job": "refresh-" + DAY, "request_id": "more", "additional_budget": 1}
        state = self.invoke(extension)
        self.assertEqual((state["status"], state["budget"], state["spent"]), ("completed", 2, 2))
        self.assertEqual(self.invoke(extension), state)
        self.assertEqual(self.invoke(first), state)
        self.assertEqual(self.events, [("catalog", "upcoming"), ("day", DAY)])
        with closing(self.replayed_database()) as store:
            self.assertEqual(store.conn.execute("SELECT count(*) FROM snapshots").fetchone()[0], 2)
            self.assertEqual(store.conn.execute("SELECT count(*) FROM attempts").fetchone()[0], 2)

    def test_duplicate_paused_job_uses_no_restore_and_emits_one_attention_line(self):
        self.empty_responses()
        first = {**self.admit, "budget": 1}
        logs = io.StringIO()
        with redirect_stdout(logs):
            self.assertEqual(self.invoke(first)["status"], "paused_budget")
            count = self.objects.download_count
            self.assertEqual(self.invoke(first)["status"], "paused_budget")
            self.assertEqual(self.invoke({"operation":"resume"})["status"], "paused_budget")
        self.assertEqual(self.objects.download_count, count)
        self.assertEqual([json.loads(line) for line in logs.getvalue().splitlines()],
                         [{"event": "archive_attention", "reason": "paused_budget"}])

    def test_completed_local_job_same_date_keeps_its_identity_and_scope(self):
        with closing(Store(self.source, ORIGIN)) as store:
            store.begin_refresh("refresh-" + DAY, date(2010, 9, 13), date.fromisoformat(DAY), True, 1)
            with store.conn:
                store.conn.execute("UPDATE refresh_job_resources SET status='skipped',skip_reason='invalid'")
            store.finish_refresh("refresh-" + DAY, 2)
        write_report(self.source, self.source / "reports", now=3)
        self.seed()
        self.empty_responses()
        self.assertEqual(self.invoke()["status"], "completed")
        with closing(self.replayed_database()) as store:
            stamps = [tuple(r) for r in store.conn.execute("SELECT id,start_day FROM refresh_jobs ORDER BY id")]
            self.assertEqual(stamps, [("aws-refresh-" + DAY, DAY), ("refresh-" + DAY, "2010-09-13")])

    def daily_responses(self, divisions=0, *, missing=None):
        ids = range(100, 100 + divisions)
        self.responses.append(response([{"UDivSeasonID": i} for i in ids]))
        self.responses.extend([response({"data": {}})] * 14)
        for ident in ids:
            self.responses.append(Response(404, b"") if ident == missing else response(empty_division(ident)))

    @staticmethod
    def scheduled(day):
        return {"operation": "scheduled", "scheduled_time": f"{day}T12:00:00Z"}

    def test_old_daily_limit_covers_85_divisions_and_pauses_at_86(self):
        self.objects.setting = "daily"
        with patch.object(hosted, "DAILY_BUDGET", 100):
            self.daily_responses(85)
            done = self.invoke(self.scheduled(DAY))
            self.assertEqual((done["status"], done["spent"]), ("completed", 100))
            self.daily_responses(86)
            paused = self.invoke(self.scheduled("2010-09-27"))
        self.assertEqual((paused["status"], paused["spent"], len(self.responses)), ("paused_budget", 100, 1))
        self.assertEqual(self.objects.read(ACTIVE)[0]["generation"], done["generation"])

    def test_old_daily_pause_keeps_its_budget_and_journal_across_upgrade(self):
        self.objects.setting = "daily"
        self.daily_responses(125)
        with patch.object(hosted, "DAILY_BUDGET", 100):
            paused = self.invoke(self.scheduled(DAY))
        self.assertEqual((paused["status"], paused["spent"], len(self.responses)), ("paused_budget", 100, 40))
        self.assertEqual(self.events[15:], [("division", str(i)) for i in range(100, 185)])
        self.assertEqual(paused["base_age_unknown"], "empty_archive")
        self.assertNotIn("base_age_seconds", paused)
        checkpoint, etag = self.objects.read(WORKER)
        del checkpoint["base_snapshot_as_of"]
        self.objects.write(WORKER, checkpoint, etag)
        legacy = self.invoke({"operation": "status"})
        self.assertEqual(legacy["base_age_unknown"], "not_recorded")
        self.assertEqual(self.invoke(self.scheduled(DAY)), legacy)
        extension = {"operation": "resume", "job": paused["job"], "request_id": "finish", "additional_budget": 40}
        done = self.invoke(extension)
        self.assertEqual((done["status"], done["spent"], done["budget"]), ("completed", 140, 140))
        self.assertEqual(self.invoke(extension), done)
        self.assertEqual(self.invoke(self.scheduled(DAY)), done)
        self.assertEqual(len(self.events), 140)

    def test_consecutive_daily_publications_refresh_every_division(self):
        self.objects.setting = "daily"
        previous = self.initial
        for day in ("2026-12-15", "2026-12-16"):
            self.advance(86400)
            start = len(self.events)
            self.daily_responses(125)
            done = self.invoke(self.scheduled(day))
            self.assertEqual((done["status"], done["spent"], done["budget"], done["gaps"]),
                             ("completed", 140, 150, 0))
            self.assertNotEqual(done["generation"], previous)
            self.assertEqual(self.objects.read(ACTIVE)[0]["generation"], done["generation"])
            previous = done["generation"]
            self.assertEqual(self.invoke(self.scheduled(day)), done)
            end = date.fromisoformat(day)
            dates = [("day", (end - timedelta(days=i)).isoformat()) for i in reversed(range(14))]
            divisions = [("division", str(i)) for i in range(100, 225)]
            self.assertEqual(self.events[start:], [("catalog", "upcoming"), *dates, *divisions])
            with closing(self.replayed_database()) as store:
                fetched = store.conn.execute("""
                    SELECT r.key, r.last_success_at, s.fetched_at FROM resources r
                    JOIN snapshots s ON s.id=r.last_success_snapshot_id
                    WHERE r.kind='division' AND s.kind=r.kind AND s.key=r.key ORDER BY r.key
                """)
                self.assertEqual(list(map(tuple, fetched)),
                                 [(key, t, t) for (_, key), t in zip(divisions, self.times[start + 15:], strict=True)])
        self.assertTrue(all(b - a >= 1 for a, b in zip(self.times, self.times[1:])))

    def test_two_queued_dates_each_have_their_own_limit(self):
        self.objects.setting = "daily"
        days = [DAY, "2010-09-27"]
        for day in days:
            queued = self.invoke(self.scheduled(day), remaining=lambda: 100)
            self.daily_responses(135)
        self.assertEqual(queued["queued_daily"], days)
        self.assertFalse(self.events)
        done = self.invoke({"operation": "resume"})
        self.assertEqual((done["status"], done["through"], done["spent"]), ("completed", days[1], 150))
        self.assertEqual(len(self.events), 300)
        with closing(self.replayed_database()) as store:
            rows = store.conn.execute("SELECT job_id, count(*) FROM refresh_job_resources GROUP BY job_id")
            self.assertEqual(dict(rows), {"aws-daily-" + day: 150 for day in days})

    def test_retry_and_interruption_use_exactly_the_remaining_two_attempts(self):
        self.objects.setting = "daily"
        daily = self.scheduled(DAY)
        self.responses.append(Response(429, b"", "300"))
        self.objects.after_write = lambda key, value: key.startswith("journal/")
        with self.assertRaisesRegex(RuntimeError, "lost response to committed write"):
            self.invoke(daily)
        self.advance(290)
        with patch.object(self, "get", side_effect=AssertionError("league request before Retry-After elapsed")):
            recovered = self.invoke(daily)
        self.assertEqual((recovered["spent"], recovered["next_request_at"]), (1, self.base_clock + 300))
        self.assertEqual(len(self.events), 1)
        self.advance(10)
        self.responses.append(RuntimeError("interrupted HTTP request"))
        self.daily_responses(133)
        with self.assertRaisesRegex(RuntimeError, "interrupted HTTP request"):
            self.invoke(daily)
        self.advance(60)
        self.assertEqual(self.invoke(daily)["status"], "interrupted")
        self.assertEqual(self.invoke(daily)["spent"], 2)
        done = self.invoke({"operation": "resume"})
        self.assertEqual((done["status"], done["spent"], done["budget"]), ("completed", 150, 150))
        self.assertEqual(self.times[1] - self.times[0], 300)
        self.assertEqual(len(self.events), 150)
        with closing(self.replayed_database()) as store:
            attempts = store.conn.execute("SELECT kind,key,outcome FROM attempts ORDER BY id")
            self.assertEqual(list(map(tuple, attempts)), [
                (*event, outcome) for event, outcome in zip(
                    self.events, ["failed", "interrupted"] + ["success"] * 148, strict=True)
            ])

    def test_lambda_pause_and_resume_return_the_process_peak_outside_the_checkpoint(self):
        self.empty_responses()
        s3 = FakeS3()
        s3.stored.update(self.objects.files)
        s3.stored[ACTIVE] = json.dumps({"generation": self.initial}).encode()
        s3.stored["settings/collection.json"] = b'{"mode":"manual"}'
        self.enterContext(patch.dict(sys.modules, fake_sdk(s3)))
        self.enterContext(patch.dict(os.environ, ARCHIVE_BUCKET="archive", ARCHIVE_SOURCE_REVISION=self.release))
        self.enterContext(patch.object(hosted, "Path", return_value=self.root / "scratch"))
        self.enterContext(patch.object(hosted, "HTTPClient", return_value=self))
        context = SimpleNamespace(get_remaining_time_in_millis=lambda: 900_000)
        with (patch.object(sys, "platform", "linux"),
              patch("resource.getrusage", return_value=SimpleNamespace(ru_maxrss=12345)) as usage):
            paused = hosted.lambda_handler({**self.admit, "budget": 1}, context)
        usage.assert_called_once_with(resource.RUSAGE_SELF)
        self.assertEqual((paused["status"], paused["peak_rss_kib"]), ("paused_budget", 12345))

        extension = {"operation": "resume", "job": paused["job"], "request_id": "finish", "additional_budget": 1}
        with (patch.object(sys, "platform", "darwin"),
              patch("resource.getrusage", return_value=SimpleNamespace(ru_maxrss=16384 * 1024))):
            done = hosted.lambda_handler(extension, context)
        self.assertEqual((done["status"], done["peak_rss_kib"]), ("completed", 16384))
        self.assertNotIn("peak_rss_kib", json.loads(s3.stored[WORKER]))
        self.assertNotIn("peak_rss_kib", hosted.lambda_handler({"operation": "status"}, None))

    def test_lambda_status_computes_age_without_reading_the_archive(self):
        self.empty_responses()
        done = self.invoke()
        published = self.now
        self.advance(600)
        self.responses.append(response([]))
        paused = self.invoke({**self.admit, "through": "2010-09-27", "budget": 1})
        self.assertEqual(paused["base_generation"], done["generation"])

        s3 = FakeS3()
        s3.stored[WORKER] = json.dumps(self.objects.read(WORKER)[0]).encode()
        with patch.dict(sys.modules, fake_sdk(s3)), patch.dict(os.environ, ARCHIVE_BUCKET="archive"):
            with patch.object(hosted.time, "time", return_value=self.now):
                status = hosted.lambda_handler({"operation": "status"}, None)
            self.assertEqual(status, paused)
            self.assertEqual(status["base_age_seconds"], 600)
            with patch.object(hosted.time, "time", return_value=published - 1):
                early = hosted.lambda_handler({"operation": "status"}, None)
            self.assertNotIn("base_age_seconds", early)
            self.assertEqual(early["base_age_unknown"], "clock_skew")
            self.assertFalse(s3.puts)

    def test_pause_reports_verified_age_until_retirement_and_following_date(self):
        self.objects.setting = "daily"
        self.daily_responses(1)
        first = self.invoke(self.scheduled(DAY))
        base = self.objects.read(ACTIVE)
        as_of = json.loads(self.objects.files[f"generations/{first['generation']}/manifest.json"])["snapshot_as_of"]
        last_fetch = self.times[-1]
        self.advance(86400)
        self.daily_responses(136, missing=100)
        paused = self.invoke(self.scheduled("2010-09-27"))
        self.assertEqual((paused["status"], paused["spent"], paused["budget"]), ("paused_budget", 150, 150))
        self.assertEqual((paused["base_generation"], paused["base_snapshot_as_of"]), (first["generation"], as_of))
        self.assertEqual(paused["base_age_seconds"], self.now - last_fetch)
        self.assertEqual(self.objects.read(ACTIVE), base)
        before = self.objects.sequence, self.objects.download_count
        self.advance(600)
        later = self.invoke({"operation": "status"})
        self.assertEqual(later, {**paused, "base_age_seconds": paused["base_age_seconds"] + 600})
        self.assertEqual((self.objects.sequence, self.objects.download_count), before)
        tomorrow = self.scheduled("2010-09-28")
        for _ in range(2):
            self.assertEqual(self.invoke(tomorrow)["queued_daily"], ["2010-09-28"])
        self.objects.lose_bundle_ack = True
        retire = {"operation": "retire", "job": paused["job"]}
        with self.assertRaisesRegex(RuntimeError, "lost bundle"):
            self.invoke(retire)
        self.assertEqual(self.objects.read(ACTIVE), base)
        retired = self.invoke(retire)
        self.assertEqual((retired["status"], retired["gaps"], retired["spent"]), ("completed_with_gaps", 2, 150))
        self.assertEqual(len(self.events), 166)
        self.assertEqual(len(self.responses), 1)
        with closing(self.replayed_database()) as store:
            gaps = store.conn.execute("""
                SELECT j.key,j.skip_reason,r.last_success_at FROM refresh_job_resources j
                JOIN resources r USING(kind,key) WHERE j.kind='division' AND j.status='skipped' ORDER BY j.key
            """)
            self.assertEqual(list(map(tuple, gaps)), [("100", "missing", last_fetch), ("235", "operator_retired", None)])
        self.responses.clear()
        self.daily_responses()
        # The catalog lists none of them now, so they fill the job up to its spare requests.
        self.responses.extend(response(empty_division(i)) for i in range(101, 226))
        recovered = self.invoke({"operation": "resume"})
        self.assertEqual((recovered["job"], recovered["status"], recovered["spent"]),
                         ("daily-2010-09-28", "completed", 140))
        self.assertNotIn("base_age_seconds", recovered)
        self.assertEqual(self.invoke(tomorrow), recovered)

    def test_frozen_interrupted_scan_is_recovered_in_published_generation(self):
        with closing(Store(self.source, ORIGIN)) as source:
            source.queue_catalog()
            source.start_attempt("catalog", "upcoming", 1)
        write_report(self.source, self.source / "reports", now=2)
        self.seed()
        self.empty_responses()
        self.assertEqual(self.invoke()["status"], "completed")
        with closing(self.replayed_database()) as archived:
            self.assertEqual([r[0] for r in archived.conn.execute("SELECT outcome FROM attempts ORDER BY id")],
                             ["interrupted", "success", "success"])
        self.assertEqual(len(self.events), 2)

    def test_scheduled_occurrence_survives_older_job_and_backoff(self):
        self.objects.setting = "daily"
        self.responses.append(Response(429, b"", "300"))
        self.assertEqual(self.invoke({**self.admit, "budget": 3})["status"], "waiting")
        later = self.scheduled("2010-09-27")
        for _ in range(2):
            waiting = self.invoke(later)
            self.assertEqual(waiting["queued_daily"], ["2010-09-27"])
            self.assertEqual(waiting["spent"], 1)
        self.advance(300)
        self.empty_responses()
        self.daily_responses()
        done = self.invoke({"operation": "resume"})
        self.assertEqual((done["job"], done["days"], done["budget"], done["spent"], done["status"]),
                         ("daily-2010-09-27", 14, 150, 15, "completed"))
        self.assertNotIn("queued_daily", done)
        self.assertEqual(self.events[-1], ("day", "2010-09-27"))
        self.assertEqual(self.invoke(later), done)
        with closing(self.replayed_database()) as archived:
            self.assertEqual(archived.conn.execute("SELECT count(*) FROM attempts").fetchone()[0], 18)

    def test_completed_narrow_manual_scope_does_not_suppress_daily(self):
        self.empty_responses()
        self.assertEqual(self.invoke()["status"], "completed")
        self.objects.setting = "daily"
        self.daily_responses()
        done = self.invoke(self.scheduled(DAY))
        self.assertEqual((done["job"], done["days"], done["spent"]), ("daily-" + DAY, 14, 15))
        self.assertEqual(len(self.events), 17)
        self.assertEqual(self.invoke(self.scheduled(DAY)), done)

    def test_same_window_different_budget_is_a_distinct_occurrence(self):
        self.objects.setting = "daily"
        self.daily_responses()
        self.assertEqual(self.invoke({**self.admit, "days": 14, "budget": 100})["status"], "completed")
        self.daily_responses()
        done = self.invoke(self.scheduled(DAY))
        self.assertEqual((done["job"], done["budget"], done["spent"]), ("daily-" + DAY, 150, 15))
        self.assertEqual(len(self.events), 30)

    def test_pre_upgrade_equivalent_manual_scope_still_coalesces_with_daily(self):
        self.objects.setting = "daily"
        self.daily_responses()
        with patch.object(hosted, "DAILY_BUDGET", 100):
            done = self.invoke({**self.admit, "days": 14, "budget": 100})
        self.assertEqual(self.invoke(self.scheduled(DAY)), done)
        self.daily_responses()
        self.invoke(self.scheduled("2010-09-27"))
        earlier = self.invoke(self.scheduled(DAY))
        self.assertEqual((earlier["job"], earlier["status"]), ("daily-" + DAY, "completed"))
        self.assertEqual(len(self.events), 30)

    def test_delayed_scheduled_duplicate_acknowledges_its_own_date(self):
        self.objects.setting = "daily"
        self.daily_responses()
        self.invoke(self.scheduled(DAY))
        self.daily_responses()
        self.invoke(self.scheduled("2010-09-27"))
        before = len(self.events)
        receipt = self.invoke(self.scheduled(DAY))
        self.assertEqual((receipt["job"], receipt["through"], receipt["status"]),
                         ("daily-" + DAY, DAY, "completed"))
        self.assertEqual(len(self.events), before)
        self.assertEqual(self.invoke({"operation":"status"})["job"], "daily-2010-09-27")

    def test_out_of_order_daily_never_reopens_an_older_manual_journal(self):
        self.objects.setting = "daily"
        self.daily_responses()
        self.invoke({**self.admit, "days": 14, "budget": 100})
        self.empty_responses()
        self.invoke({**self.admit, "through": "2010-09-27"})
        self.daily_responses()
        self.assertEqual(self.invoke(self.scheduled("2010-09-25"))["status"], "completed")
        with self.assertRaisesRegex(ValueError, "older"):
            self.invoke(self.admit)
        self.assertEqual(len(self.events), 32)

    def test_schedule_is_preserved_across_lost_enqueue_ack_and_no_work_time(self):
        self.objects.setting = "daily"
        self.objects.after_write = lambda key, state: key == WORKER and bool(state.get("queued_daily"))
        with self.assertRaisesRegex(RuntimeError, "lost response"):
            self.invoke(self.scheduled(DAY))
        pending = self.invoke(self.scheduled(DAY), remaining=lambda: 1)
        self.assertEqual(pending["queued_daily"], [DAY])
        self.assertFalse(self.events)
        self.daily_responses()
        self.assertEqual(self.invoke({"operation":"resume"})["spent"], 15)
        self.assertEqual(len(self.events), 15)

    def test_retirement_survives_lost_bundle_ack_and_closed_gate(self):
        self.empty_responses()
        self.invoke({**self.admit, "budget": 1})
        self.objects.setting = "off"
        self.objects.lose_bundle_ack = True
        retire = {"operation":"retire", "job":"refresh-" + DAY}
        with self.assertRaisesRegex(RuntimeError, "lost bundle receipt"):
            self.invoke(retire)
        uploads = set(self.objects.files)
        self.advance(600)
        closed = self.invoke(retire)
        self.assertEqual((closed["status"], closed["gaps"], closed["spent"]),
                         ("completed_with_gaps", 1, 1))
        self.assertEqual({key for key in self.objects.files if key.endswith("tar.gz")},
                         {key for key in uploads if key.endswith("tar.gz")})
        self.assertEqual(self.events, [("catalog", "upcoming")])

    def test_prior_manual_date_is_rejected_explicitly(self):
        self.empty_responses()
        self.invoke()
        with self.assertRaisesRegex(ValueError, "older"):
            self.invoke({**self.admit, "through": "2010-09-24"})
        self.assertEqual(len(self.events), 2)

    def test_retire_keeps_accepted_work_and_budget_and_releases_another_job(self):
        self.objects.setting = "daily"
        self.responses.extend([Response(200, b"[]"), Response(503, b"", "300")])
        first = self.invoke()
        self.assertEqual(first["status"], "paused_budget")
        later = self.scheduled("2010-09-27")
        self.invoke(later)
        target = {"operation": "retire", "job": first["job"]}
        with self.assertRaisesRegex(ValueError, "current"):
            self.invoke({**target, "job": "refresh-2010-09-27"})
        closed = self.invoke(target)
        self.assertEqual((closed["status"], closed["spent"], closed["gaps"], closed["retired"]),
                         ("completed_with_gaps", 2, 1, True))
        self.assertEqual(closed["queued_daily"], ["2010-09-27"])
        self.assertEqual(closed["next_request_at"], first["next_request_at"])
        self.assertEqual(self.invoke(target), closed)
        self.assertEqual(len(self.events), 2)
        with closing(self.replayed_database()) as archived:
            self.assertEqual([r[0] for r in archived.conn.execute("SELECT outcome FROM attempts ORDER BY id")],
                             ["success", "failed"])
            self.assertEqual(archived.conn.execute("SELECT count(*) FROM snapshots").fetchone()[0], 1)
            self.assertEqual(archived.conn.execute(
                "SELECT skip_reason FROM refresh_job_resources WHERE kind='day'").fetchone()[0], "operator_retired")
        self.assertEqual(self.invoke({"operation": "resume"})["job"], "daily-2010-09-27")
        self.assertEqual(len(self.events), 2)
        self.advance(300)
        self.daily_responses()
        finished = self.invoke({"operation": "resume"})
        self.assertEqual(finished["status"], "completed_with_gaps")
        self.assertFalse(finished.get("retired"))
        with self.assertRaisesRegex(ValueError, "current"):
            self.invoke(target)

    def test_unfinished_imported_job_prevents_admission(self):
        with closing(Store(self.source, ORIGIN)) as store:
            store.begin_refresh("local-in-progress", date.fromisoformat(DAY), date.fromisoformat(DAY), True, 1)
        write_report(self.source, self.source / "reports", now=3)
        self.seed()
        with self.assertRaisesRegex(ValueError, "unfinished source"):
            self.invoke()
        self.assertEqual(self.invoke({"operation":"status"}), {"status": "idle"})
        self.assertEqual(self.events, [])

    def test_typo_future_date_cannot_advance_high_water(self):
        with self.assertRaisesRegex(ValueError, "in the future"):
            self.invoke({**self.admit, "through": "2099-01-31"})
        self.assertNotIn(WORKER, self.objects.data)

    def test_lost_bundle_receipt_reuses_immutable_content_across_later_invocations(self):
        self.empty_responses()
        self.objects.lose_bundle_ack = True
        with self.assertRaisesRegex(RuntimeError, "lost bundle receipt"):
            self.invoke()
        keys_after_lost_write = {k for k in self.objects.files if k.endswith("/archive.tar.gz")}
        self.assertEqual(len(keys_after_lost_write), 2)
        self.advance(600)
        self.assertEqual(self.invoke({"operation":"resume"})["status"], "completed")
        self.assertEqual({k for k in self.objects.files if k.endswith("/archive.tar.gz")}, keys_after_lost_write)
        self.assertEqual(len(self.events), 2)

    def test_crash_after_journal_before_control_ack_replays_once(self):
        self.objects.after_write = lambda key, value: key.startswith("journal/")
        self.empty_responses()
        with self.assertRaisesRegex(RuntimeError, "lost response"):
            self.invoke()
        self.advance(60)
        self.assertEqual(self.invoke({"operation": "resume"})["status"], "completed")
        self.assertEqual(len(self.events), 2)
        with closing(self.replayed_database()) as store:
            self.assertEqual(store.conn.execute("SELECT count(*) FROM snapshots").fetchone()[0], 2)

    def test_crash_before_durable_reply_requires_an_explicit_resume_and_stays_charged(self):
        self.responses.append(RuntimeError("lost process after HTTP"))
        self.empty_responses()
        with self.assertRaisesRegex(RuntimeError, "lost process"):
            self.invoke({**self.admit, "budget": 3})
        self.assertEqual(self.invoke({"operation": "resume"})["spent"], 1)
        self.advance(60)
        self.assertEqual(self.invoke({"operation": "resume"})["status"], "interrupted")
        self.assertEqual(self.invoke({**self.admit, "budget": 3})["status"], "interrupted")
        self.assertEqual(self.invoke({"operation": "resume"})["status"], "completed")
        with closing(self.replayed_database()) as store:
            self.assertEqual([r[0] for r in store.conn.execute("SELECT outcome FROM attempts ORDER BY id")],
                             ["interrupted", "success", "success"])

    def test_failed_pointer_response_does_not_repeat_request_or_replace_generation(self):
        self.empty_responses()
        self.objects.after_write = lambda key, value: key == ACTIVE
        with self.assertRaisesRegex(RuntimeError, "lost response"):
            self.invoke()
        generation = self.objects.read(ACTIVE)[0]["generation"]
        state = self.invoke({"operation": "resume"})
        self.assertEqual((state["status"], state["generation"]), ("completed", generation))
        self.assertEqual(len(self.events), 2)

    def test_stale_base_refuses_more_requests(self):
        self.empty_responses()
        self.invoke({**self.admit, "budget": 1})
        self.objects.write(ACTIVE, {"generation": "b" * 64}, self.objects.read(ACTIVE)[1])
        with self.assertRaises(Conflict):
            self.invoke({"operation": "resume"})
        self.assertEqual(len(self.events), 1)

    def test_long_retry_after_survives_a_new_invocation(self):
        self.responses.append(Response(429, b"ignored", "300"))
        self.empty_responses()
        self.assertEqual(self.invoke({**self.admit, "budget": 3})["status"], "waiting")
        self.advance(250)
        self.assertEqual(self.invoke({"operation": "resume"})["spent"], 1)
        self.assertEqual(len(self.events), 1)
        self.advance(50)
        self.assertEqual(self.invoke({"operation": "resume"})["status"], "completed")
        self.assertEqual(len(self.events), 3)

    def test_failed_source_gaps_and_authentication_blocks(self):
        self.responses.extend([Response(200, b"[]"), Response(200, b'{"private":"never-retained"}')])
        result = self.invoke()
        self.assertEqual((result["status"], result["gaps"]), ("completed_with_gaps", 1))
        self.assertNotIn("never-retained", json.dumps(self.objects.data))
        with closing(self.replayed_database()) as store:
            self.assertEqual(store.conn.execute("SELECT status FROM resources WHERE kind='day'").fetchone()[0], "invalid")
        self.responses.append(Response(403, b"secret"))
        tomorrow = {**self.admit, "through": "2010-09-27"}
        self.assertEqual(self.invoke(tomorrow)["status"], "blocked")
        self.assertEqual(self.invoke({"operation": "resume"})["status"], "blocked")
        self.assertEqual(len(self.events), 3)

    def test_explicitly_retry_a_blocked_request(self):
        self.responses.extend([Response(401, b"denied"), Response(200, b"[]"), Response(200, b'{"data":{}}')])
        self.assertEqual(self.invoke({**self.admit, "budget": 3})["status"], "blocked")
        retry = {"operation": "resume", "job": "refresh-" + DAY, "retry_blocked_attempt": 1}
        self.assertEqual(self.invoke(retry)["status"], "completed")
        self.assertEqual(self.invoke(retry)["spent"], 3)
        with closing(self.replayed_database()) as store:
            self.assertEqual([r[0] for r in store.conn.execute("SELECT outcome FROM attempts ORDER BY id")],
                             ["blocked", "success", "success"])

    def test_collection_mode_gates_manual_scheduled_and_each_upstream_call(self):
        self.objects.setting = "off"
        self.assertEqual(self.invoke()["status"], "collection_disabled")
        self.assertNotIn(WORKER, self.objects.data)
        self.objects.setting = "manual"
        self.assertEqual(self.invoke({"operation":"scheduled", "scheduled_time":"2026-11-25T12:00:00Z"})["status"],
                         "collection_disabled")
        self.assertNotIn(WORKER, self.objects.data)
        self.empty_responses()

        def stop_after_request(key, state):
            if key.startswith("journal/"):
                self.objects.setting = "off"
            return False

        self.objects.after_write = stop_after_request
        self.assertEqual(self.invoke()["status"], "collection_disabled")
        self.assertEqual(len(self.events), 1)
        self.assertEqual(self.invoke({"operation": "status"})["spent"], 1)
        self.objects.after_write = None
        self.objects.setting = "daily"
        self.assertEqual(self.invoke({"operation": "resume"})["status"], "completed")

    def test_known_gap_survives_without_refetch(self):
        with closing(Store(self.source, ORIGIN)) as store:
            target = date.fromisoformat(DAY)
            store.queue_interval(target, target)
            attempt = store.start_attempt("day", DAY, 1)
            store.fail(attempt, "invalid", 200, "invalid_source_response", "a"*64, None, 2)
        write_report(self.source, self.source / "reports", now=3)
        self.seed()
        self.responses.append(Response(200, b"[]"))
        result = self.invoke()
        self.assertEqual((result["status"], result["gaps"]), ("completed_with_gaps", 1))
        self.assertEqual(self.events, [("catalog", "upcoming")])

    def test_deadline_does_not_start_a_request_and_status_is_read_only(self):
        self.assertEqual(self.invoke({"operation": "status"}), {"status": "idle"})
        self.assertNotIn(WORKER, self.objects.data)
        self.assertEqual(self.invoke(remaining=lambda: 214)["spent"], 0)
        self.assertEqual(self.events, [])

    def test_event_allowlist_and_boise_time(self):
        op, params = scope({"operation":"scheduled", "scheduled_time":"2026-11-25T06:59:00Z"})
        self.assertEqual((op, params["through"]), ("scheduled", "2026-11-24"))
        for event in ({**self.admit, "url": "https://other.invalid"}, {**self.admit, "days": 100},
                      {**self.admit, "budget": True}, {"operation": "delete"}):
            with self.assertRaises(ValueError):
                self.invoke(event)

    def test_scheduled_allowance_is_not_a_manual_budget_or_event_field(self):
        extension = {"operation": "resume", "job": "daily-" + DAY, "request_id": "extra"}
        for event in ({**self.admit, "budget": 101}, {**self.scheduled(DAY), "budget": 150},
                      {**extension, "additional_budget": 101}):
            with self.subTest(event=event), self.assertRaises(ValueError):
                scope(event)

    def test_real_transport_with_loopback_and_private_fields_filtered(self):
        routes = {request_path("catalog", "upcoming"): (200, [], {}),
                  request_path("day", DAY): (200, {"data": {}}, {})}
        with FixtureServer(routes) as server:
            transport = HTTPClient(server.origin)
            # The test pipes the port-bound loopback transport into the same
            # collector that validates the staged production-origin manifest.
            class LocalTransport:
                base_url = ORIGIN
                get = staticmethod(transport.get)

            self.assertEqual(self.invoke(remaining=lambda: 215, client=LocalTransport())["status"], "completed")
            self.assertEqual(len(server.calls), 2)
            for _, headers in server.calls:
                self.assertTrue({"authorization", "cookie"}.isdisjoint(key.lower() for key in headers))


class TransferBoundsTests(unittest.TestCase):
    def test_json_documents_and_manifest_declared_bytes_are_bounded_before_read(self):
        from scripts.boise_collect.hosted_storage import S3Objects

        class Body(io.BytesIO):
            def read(self, *args):
                raise AssertionError("object exceeds allowed length")

        class Client:
            def get_object(self, **kwargs):
                return {"Body": Body(), "ContentLength": 2 * 1024**2, "ETag": "etag"}

        objects = S3Objects(Client(), "fixture")
        with self.assertRaisesRegex(ValueError, "size limit"):
            objects.read(WORKER)
        with tempfile.TemporaryDirectory() as tmp:
            with self.assertRaisesRegex(ValueError, "transfer length"):
                objects.download("generations/fixture/archive.tar.gz", Path(tmp) / "archive", 8, exact=True)
