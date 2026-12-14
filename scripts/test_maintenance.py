"""Run offline from the repository root with python3 scripts/test_maintenance.py."""

import io
import os
import subprocess
import tempfile
import unittest
from contextlib import chdir, redirect_stdout
from pathlib import Path
from unittest.mock import patch

import deploy_catch_up as deploy
import go_patch


class DeployTests(unittest.TestCase):
    def test_real_deploy_paths(self):
        files = subprocess.check_output(
            ["git", "ls-files", "--", *deploy.pathspecs()], text=True
        ).splitlines()
        for path in ("cmd/soccer/main.go", "internal/api/api.go", "go.mod", "go.sum",
                     "infra/.terraform.lock.hcl", "infra/environments/dev.tfvars",
                     "scripts/smoke.sh", "Taskfile.yaml", ".github/workflows/deploy.yml"):
            self.assertIn(path, files)
        for prefix in ("README.md", "infra/bootstrap/", "infra/tests/", "infra/archive/",
                       "infra/environments/archive-"):
            self.assertFalse(any(path.startswith(prefix) for path in files), prefix)

    def test_missed_update_and_later_deploy_attempts(self):
        workflow = Path(".github/workflows/deploy.yml")
        source = workflow.read_bytes()
        directory = self.enterContext(tempfile.TemporaryDirectory())
        self.enterContext(chdir(directory))
        self.enterContext(patch.dict(os.environ, GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1"))
        subprocess.run(["git", "init", "-q", "-b", "main"], check=True)

        def commit(path, content):
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(content)
            subprocess.run(["git", "add", "--", str(path)], check=True)
            subprocess.run(["git", "-c", "user.name=Test", "-c", "user.email=test@example.invalid",
                            "commit", "-qm", str(path)], check=True)
            return subprocess.check_output(["git", "rev-parse", "HEAD"], text=True).strip()

        success = {"head_sha": commit(workflow, source), "conclusion": "success"}
        commit(Path("infra/archive/.terraform.lock.hcl"), b"archive")
        self.assertFalse(deploy.needed([success]))
        update = commit(Path("infra/.terraform.lock.hcl"), b"calendar")
        commit(Path("README.md"), b"docs")
        self.assertTrue(deploy.needed([success]))
        for result in (None, "failure", "cancelled", "success"):
            attempt = {"head_sha": update, "conclusion": result}
            self.assertFalse(deploy.needed([attempt, success]))
        commit(Path("go.sum"), b"new module")
        waiting = {"head_sha": update, "conclusion": None}
        self.assertTrue(deploy.needed([waiting, success]))
        with self.assertRaises(SystemExit):
            deploy.needed([waiting])

    def test_diff_error_is_not_a_change(self):
        with patch("subprocess.run", return_value=subprocess.CompletedProcess([], 128)):
            with self.assertRaises(subprocess.CalledProcessError):
                deploy.changed("a" * 40, ["go.mod"])


class GoTests(unittest.TestCase):
    def test_only_newer_stable_patch(self):
        releases = [{"stable": True, "version": "go" + v}
                    for v in ("1.28.1", "1.27.10", "1.27.9", "1.26.12")]
        releases.append({"stable": False, "version": "go1.27.11"})
        with self.assertRaisesRegex(SystemExit, r"1\.27\.10"):
            go_patch.check("1.27.9", releases)
        go_patch.check("1.27.10", releases)

    def test_reads_the_pinned_version_without_changing_it(self):
        directory = self.enterContext(tempfile.TemporaryDirectory())
        self.enterContext(chdir(directory))
        mod = Path("go.mod")
        feed = b'[{"version":"go1.27.5","stable":true}]'
        mod.write_text("module example.test/soccer\n\ngo 1.27.4\n")
        with patch.object(go_patch, "urlopen", return_value=io.BytesIO(feed)):
            with self.assertRaisesRegex(SystemExit, r"1\.27\.5"):
                go_patch.main()
        self.assertEqual(mod.read_text().splitlines()[-1], "go 1.27.4")
        mod.write_text("go 1.27.5\n")
        with patch.object(go_patch, "urlopen", return_value=io.BytesIO(feed)):
            go_patch.main()

    def test_feed_problems_warn(self):
        for response in (OSError(), io.BytesIO(b"invalid"), io.BytesIO(b"[]")):
            with (
                patch.object(go_patch, "urlopen", side_effect=[response]),
                redirect_stdout(io.StringIO()) as log,
            ):
                go_patch.main()
                self.assertIn("::warning::", log.getvalue())


if __name__ == "__main__":
    unittest.main()
