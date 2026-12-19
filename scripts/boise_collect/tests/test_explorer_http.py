"""Exercise the loopback HTTP boundary without opening the real archive."""

from contextlib import closing, redirect_stderr
import http.client
import io
import json
from pathlib import Path
import selectors
import subprocess
import sys
import tempfile
import threading
import unittest
from unittest.mock import patch

from scripts.boise_collect import explorer
from scripts.boise_collect.explorer_data import Archive, QueryError, RecordNotFound
from scripts.boise_collect.model import parse_response
from scripts.boise_collect.report import write_report
from scripts.boise_collect.store import Store
from scripts.boise_collect.tests.test_explorer_data import ABSENT_TEAM, SPARSE_TEAM, CountingOrder, synthetic_archive


class FakeArchive:
    def __init__(self):
        self.calls = []
        self.reloads = 0

    def overview(self):
        return {"counts": {"games": 2}, "reloads": self.reloads}

    def coverage(self):
        return {"validated_dates": 1}

    def schema(self):
        return {"tables": ["games"]}

    def list_items(self, kind, params):
        self.calls.append(("list", kind, params))
        if "unknown" in params:
            raise QueryError("Unknown filter")
        return {"items": [{"id": "1"}], "total": 1, "limit": 50, "offset": 0}

    def detail(self, kind, ident):
        self.calls.append(("detail", kind, ident))
        if ident == "999":
            raise RecordNotFound("Record not found")
        if ident == "500":
            raise RuntimeError("private diagnostic text")
        return {"item": {"id": ident}}

    def sql(self, statement):
        self.calls.append(("sql", statement))
        if not statement.startswith("SELECT"):
            raise QueryError("Only read-only SQL is supported")
        return {"columns": ["value"], "rows": [[1]], "truncated": False,
                "row_limit": 200, "elapsed_ms": 1}

    def reload(self):
        self.reloads += 1


class ExplorerHTTPTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.root = Path(self.temporary.name)
        self.web = self.root / "web"
        self.web.mkdir()
        for name, content in (("index.html", "<!doctype html><title>Archive</title>"),
                              ("app.css", "body { color: navy; }"),
                              ("app.js", "document.title = 'Archive';"),
                              ("app-icon.svg", '<svg xmlns="http://www.w3.org/2000/svg"/>')):
            (self.web / name).write_text(content)
        self.archive = FakeArchive()
        self.web_patch = patch.object(explorer, "WEB", self.web)
        self.web_patch.start()
        with patch.object(explorer, "Archive", return_value=self.archive) as constructor:
            self.server = explorer.make_server(self.root, port=0)
        constructor.assert_called_once_with(self.root)
        self.port = self.server.server_address[1]
        self.authority = f"127.0.0.1:{self.port}"
        self.thread = threading.Thread(target=self.server.serve_forever,
                                       kwargs={"poll_interval": 0.01}, daemon=True)
        self.thread.start()

    def tearDown(self):
        self.server.shutdown()
        self.server.server_close()
        self.thread.join(timeout=5)
        self.web_patch.stop()
        self.temporary.cleanup()

    def request(self, method, target, body=None, headers=None):
        connection = http.client.HTTPConnection("127.0.0.1", self.port, timeout=5)
        try:
            connection.request(method, target, body=body, headers=headers or {})
            response = connection.getresponse()
            raw = response.read()
            result = json.loads(raw) if response.getheader("Content-Type", "").startswith("application/json") else raw
            return response.status, dict(response.getheaders()), result
        finally:
            connection.close()

    def test_only_loopback_is_bound_and_explicit_static_routes_are_served(self):
        self.assertEqual(self.server.server_address[0], "127.0.0.1")
        for path, content_type in (("/", "text/html"), ("/app.css", "text/css"),
                                   ("/app.js", "text/javascript"), ("/app-icon.svg", "image/svg+xml")):
            with self.subTest(path=path):
                status, headers, body = self.request("GET", path)
                self.assertEqual(status, 200)
                self.assertTrue(headers["Content-Type"].startswith(content_type))
                self.assertEqual(headers["Cache-Control"], "no-store")
                self.assertIn("script-src 'self'", headers["Content-Security-Policy"])
                self.assertIn("frame-ancestors 'none'", headers["Content-Security-Policy"])
                self.assertNotIn("Access-Control-Allow-Origin", headers)
                self.assertTrue(body)
        for target in ("/web/", "/../collector.sqlite3", "/%2e%2e/collector.sqlite3", "/index.html", "/favicon.ico"):
            self.assertEqual(self.request("GET", target)[0], 404)

    def test_api_routes_forward_only_supported_kinds_and_single_value_filters(self):
        for path in ("overview", "coverage", "schema"):
            self.assertEqual(self.request("GET", "/api/" + path)[0], 200)
        for kind in ("sessions", "divisions", "teams", "players", "games"):
            self.assertEqual(self.request("GET", f"/api/{kind}?search=Team%20One&limit=20")[0], 200)
            self.assertIn(("list", kind, {"search": "Team One", "limit": "20"}), self.archive.calls)
            self.assertEqual(self.request("GET", f"/api/{kind}/123")[2], {"item": {"id": "123"}})
        for target, expected in (("/api/unknown", 404), ("/api/games/1/extra", 404),
                                 ("/api/games?limit=1&limit=2", 400),
                                 ("/api/games?unknown=x", 400), ("/api/overview?search=x", 400)):
            with self.subTest(target=target):
                self.assertEqual(self.request("GET", target)[0], expected)

    def test_host_is_exact_loopback_authority_including_port(self):
        for host in ("attacker.example", f"127.0.0.1:{self.port + 1}",
                     f"127.0.0.1.attacker.example:{self.port}", f"localhost.:{self.port}"):
            with self.subTest(host=host):
                self.assertEqual(self.request("GET", "/api/overview", headers={"Host": host})[0], 403)
        host = f"localhost:{self.port}"
        self.assertEqual(self.request("GET", "/api/overview", headers={"Host": host, "Origin": "http://" + host})[0], 200)
        for hosts in ([], [self.authority, self.authority]):
            connection = http.client.HTTPConnection("127.0.0.1", self.port, timeout=5)
            try:
                connection.putrequest("GET", "/api/overview", skip_host=True)
                for host in hosts:
                    connection.putheader("Host", host)
                connection.endheaders()
                response = connection.getresponse()
                self.assertEqual(response.status, 403)
                self.assertIn("error", json.loads(response.read()))
            finally:
                connection.close()

    def test_sparse_team_page_and_empty_result_skip_the_global_order(self):
        synthetic_archive(self.root)
        archive = self.server.archive = Archive(self.root)
        order = CountingOrder(archive._state["order"]["games"])
        archive._state["order"]["games"] = order
        status, _, page = self.request("GET", f"/api/games?team={SPARSE_TEAM}&limit=1&offset=1")
        self.assertEqual(status, 200)
        self.assertEqual(page, {"items": [archive.detail("games", "999")["item"]], "total": 2, "limit": 1, "offset": 1,
                                "snapshot": page["snapshot"]})
        status, _, empty = self.request("GET", f"/api/games?team={ABSENT_TEAM}&limit=5&offset=2")
        self.assertEqual(status, 200)
        self.assertEqual(empty, {"items": [], "total": 0, "limit": 5, "offset": 2,
                                 "snapshot": page["snapshot"]})
        self.assertEqual(order.visits, 0)

    def test_head_to_head_filters_and_summarizes_through_the_games_route(self):
        synthetic_archive(self.root)
        self.server.archive = Archive(self.root)
        pages = {}
        for team, opponent in (("31", "32"), ("32", "31")):
            status, _, pages[team] = self.request("GET", f"/api/games?team={team}&opponent={opponent}&limit=50&offset=50")
            self.assertEqual(status, 200)
            self.assertEqual((pages[team]["total"], len(pages[team]["items"])), (1000, 50))
            self.assertEqual((pages[team]["head_to_head"]["scored"], pages[team]["head_to_head"]["unscored"]), (857, 143))
        self.assertEqual(pages["31"]["items"], pages["32"]["items"])
        self.assertEqual((pages["31"]["head_to_head"]["won"], pages["31"]["head_to_head"]["lost"]), (857, 0))
        self.assertEqual((pages["32"]["head_to_head"]["won"], pages["32"]["head_to_head"]["lost"]), (0, 857))
        for query, message in (("opponent=32", "opponent needs a team to compare with"),
                               ("team=31&opponent=31", "team and opponent must be different registrations")):
            with self.subTest(query=query):
                status, _, body = self.request("GET", "/api/games?" + query)
                self.assertEqual((status, body), (400, {"error": message}))

    def test_export_batches_rebuild_the_filtered_list_and_expose_a_reload(self):
        synthetic_archive(self.root)
        self.server.archive = Archive(self.root)

        def walk(filters, limit):
            ids, snapshots = [], set()
            while True:
                status, _, page = self.request("GET", f"/api/games?{filters}&limit={limit}&offset={len(ids)}")
                self.assertEqual(status, 200)
                ids += [item["id"] for item in page["items"]]
                snapshots.add(page["snapshot"])
                if len(ids) >= page["total"]:
                    return ids, snapshots
        for filters, total in (("team=31", 2001), ("team=31&opponent=32&status=scored&from=2011-03-01&to=2011-09-30", 163)):
            with self.subTest(filters=filters):
                ids, snapshots = walk(filters, 200)
                self.assertEqual((len(ids), len(set(ids)), len(snapshots)), (total, total, 1))
                self.assertEqual((ids, snapshots), walk(filters, 50))
        self.assertEqual(self.request("POST", "/api/reload")[0], 200)
        self.assertNotIn(self.request("GET", "/api/games?team=31&limit=200&offset=200")[2]["snapshot"], snapshots)

    def test_coverage_separates_the_saved_verdict_from_evidence_checked_on_reload(self):
        with closing(Store(self.root, "http://127.0.0.1:12345")) as store:
            store.queue_catalog()
            attempt = store.start_attempt("catalog", "upcoming", 10)
            snapshot = store.succeed(attempt, parse_response("catalog", "upcoming", []), "a" * 64, 11)
            path = store.conn.execute("SELECT evidence_path FROM snapshots WHERE id=?", (snapshot,)).fetchone()[0]
        write_report(self.root, self.root / "reports")
        self.server.archive = Archive(self.root)
        (self.root / path).unlink()
        self.assertEqual(self.request("POST", "/api/reload")[0], 200)
        status, _, coverage = self.request("GET", "/api/coverage")
        self.assertEqual(status, 200)
        self.assertEqual(coverage["snapshot_evidence"], {
            "failed": [{"snapshot_id": snapshot, "kind": "catalog", "key": "upcoming", "reason": "missing_file"}],
            "unchecked": [],
        })
        self.assertEqual(coverage["archive_report"]["status"], "current")
        self.assertIs(coverage["archive_report"]["evidence_complete"], True)
        self.assertIsNone(coverage["catalog"]["division_count"])

    def test_nonfinite_saved_report_numbers_leave_coverage_available(self):
        Store(self.root, "http://127.0.0.1:12345").close()
        report = write_report(self.root, self.root / "reports")
        report["coverage"]["by_year"] = [{"year": "2010", "requested_dates": "number-token"}]
        encoded = json.dumps(report)
        self.server.archive = Archive(self.root)
        for token in ("NaN", "Infinity", "-Infinity", "1e400"):
            with self.subTest(token=token):
                (self.root / "reports/coverage.json").write_text(encoded.replace('"number-token"', token))
                self.assertEqual(self.request("POST", "/api/reload")[0], 200)
                status, _, coverage = self.request("GET", "/api/coverage")
                self.assertEqual(status, 200)
                self.assertEqual(coverage["archive_report"]["status"], "unreadable")
                self.assertEqual(coverage["snapshot_evidence"], {"failed": [], "unchecked": []})

    def test_api_rejects_cross_origin_and_cross_site_before_archive_access(self):
        for headers in ({"Origin": "https://attacker.example"}, {"Origin": "null"},
                        {"Origin": f"http://localhost:{self.port}"},
                        {"Sec-Fetch-Site": "cross-site"}):
            with self.subTest(headers=headers):
                status, _, body = self.request("POST", "/api/query", b'{"sql":"SELECT 1"}',
                                               {"Content-Type": "application/json", **headers})
                self.assertEqual(status, 403)
                self.assertIn("error", body)
        self.assertEqual(self.archive.calls, [])
        self.assertEqual(self.request("GET", "/api/overview", headers={"Origin": "http://" + self.authority})[0], 200)

    def test_query_and_reload_use_json_and_the_same_origin_boundary(self):
        status, _, result = self.request("POST", "/api/query", json.dumps({"sql": "SELECT 1"}),
                                         {"Content-Type": "application/json; charset=utf-8"})
        self.assertEqual(status, 200)
        self.assertEqual(result["rows"], [[1]])
        self.assertEqual(self.archive.calls[-1], ("sql", "SELECT 1"))
        self.assertEqual(self.request("POST", "/api/query", '{"sql":"DELETE FROM games"}',
                                      {"Content-Type": "application/json"})[0], 400)
        for body, headers in ((None, {}), ("{}", {"Content-Type": "application/json"})):
            self.assertEqual(self.request("POST", "/api/reload", body, headers)[0], 200)
        self.assertEqual(self.archive.reloads, 2)
        self.assertEqual(self.request("POST", "/api/reload", '{"extra":true}',
                                      {"Content-Type": "application/json"})[0], 400)
        self.assertEqual(self.request("GET", "/api/query")[0], 405)
        self.assertEqual(self.request("DELETE", "/api/games/1")[0], 405)

    def test_invalid_and_oversized_request_bodies_never_reach_query(self):
        for raw in ("not json", "[]", "null", '{"sql":5}', '{"sql":"SELECT 1","extra":1}',
                    '{"sql":"SELECT 1","sql":"SELECT 2"}', "[" * 1500 + "]" * 1500):
            with self.subTest(raw=raw):
                status, _, body = self.request("POST", "/api/query", raw, {"Content-Type": "application/json"})
                self.assertEqual(status, 400)
                self.assertIn("error", body)
        self.assertEqual(self.request("POST", "/api/query", '{}', {"Content-Type": "text/plain"})[0], 400)
        self.assertEqual(self.request("POST", "/api/query", b"x" * (explorer.MAX_BODY + 1),
                                      {"Content-Type": "application/json"})[0], 413)
        self.assertEqual(self.request("POST", "/api/query", b"", {"Transfer-Encoding": "chunked"})[0], 400)
        self.assertEqual(self.archive.calls, [])
        self.assertEqual(self.request("GET", "/api/games?search=" + "x" * explorer.MAX_TARGET)[0], 414)

    def test_ambiguous_or_excessive_body_lengths_are_rejected(self):
        for lengths, expected in ((["1", "1"], 400), (["-1"], 400), (["x"], 400),
                                  (["9" * 5000], 413), ([], 400)):
            with self.subTest(lengths=[value[:20] for value in lengths]):
                connection = http.client.HTTPConnection("127.0.0.1", self.port, timeout=5)
                try:
                    connection.putrequest("POST", "/api/query")
                    connection.putheader("Content-Type", "application/json")
                    for value in lengths:
                        connection.putheader("Content-Length", value)
                    connection.endheaders()
                    response = connection.getresponse()
                    self.assertEqual(response.status, expected)
                    self.assertIn("error", json.loads(response.read()))
                finally:
                    connection.close()
        self.assertEqual(self.archive.calls, [])

    def test_response_size_is_bounded(self):
        with patch.object(self.archive, "overview", return_value={"value": "x" * 200}), patch.object(explorer, "MAX_RESPONSE", 100):
            status, _, body = self.request("GET", "/api/overview")
        self.assertEqual(status, 413)
        self.assertIn("error", body)

    def test_error_responses_are_structured_and_requests_are_not_logged(self):
        stderr = io.StringIO()
        with redirect_stderr(stderr):
            self.assertEqual(self.request("GET", "/api/games/999")[0], 404)
            status, _, body = self.request("GET", "/api/games/500")
        self.assertEqual(status, 500)
        self.assertIn("error", body)
        self.assertNotIn("private diagnostic", json.dumps(body))
        self.assertEqual(stderr.getvalue(), "")

    def test_help_needs_no_database(self):
        result = subprocess.run([sys.executable, "-m", "scripts.boise_collect.explorer", "--help"],
                                cwd=Path(__file__).resolve().parents[3], capture_output=True, text=True, timeout=10)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("--data-dir", result.stdout)
        self.assertIn("--port", result.stdout)

    def test_foreground_main_stops_cleanly_on_sigterm(self):
        script = """from unittest.mock import patch
from scripts.boise_collect.explorer import main
with patch('scripts.boise_collect.explorer.Archive'):
    raise SystemExit(main(['--data-dir', '/not-an-archive', '--port', '0']))
"""
        process = subprocess.Popen([sys.executable, "-c", script],
                                   cwd=Path(__file__).resolve().parents[3],
                                   stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        try:
            with selectors.DefaultSelector() as selector:
                selector.register(process.stdout, selectors.EVENT_READ)
                self.assertTrue(selector.select(5), "server did not announce its address")
            address = process.stdout.readline().strip()
            self.assertIn("http://127.0.0.1:", address)
            port = int(address.rsplit(":", 1)[1].rstrip("/"))
            process.terminate()
            stdout, stderr = process.communicate(timeout=5)
            self.assertEqual(process.returncode, 0, stdout + stderr)
            connection = http.client.HTTPConnection("127.0.0.1", port, timeout=1)
            try:
                with self.assertRaises(OSError):
                    connection.connect()
            finally:
                connection.close()
        finally:
            if process.poll() is None:
                process.kill()
            process.communicate()


if __name__ == "__main__":
    unittest.main()
