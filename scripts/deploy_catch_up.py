"""Compare this checkout with Deploy runs on main. Dispatch is a separate job."""

import json
import os
import re
import subprocess


def pathspecs():
    # Use the runner's Ruby YAML reader (YAML 1.1 reads unquoted "on" as true).
    paths = subprocess.check_output([
        "ruby", "-ryaml", "-e",
        'w = YAML.safe_load(File.read(ARGV[0])); puts (w["on"] || w[true]).fetch("push").fetch("paths")',
        ".github/workflows/deploy.yml",
    ], text=True).splitlines()
    if not paths:
        raise SystemExit("Deploy has no paths to compare")
    return [":(exclude,glob)" + p[1:] if p.startswith("!") else ":(glob)" + p for p in paths]


def changed(sha, paths):
    if not re.fullmatch("[0-9a-f]{40}", sha):
        raise SystemExit("Invalid Deploy SHA")
    diff = subprocess.run(["git", "diff", "--quiet", "--no-renames", sha, "HEAD", "--", *paths])
    if diff.returncode == 1:
        return True
    diff.check_returncode()
    return False


def runs():
    endpoint = "repos/{owner}/{repo}/actions/workflows/deploy.yml/runs?branch=main&per_page=100"
    page = 1
    while True:
        batch = json.loads(subprocess.check_output(["gh", "api", f"{endpoint}&page={page}"]))["workflow_runs"]
        yield from batch
        if len(batch) < 100:
            return
        page += 1


def needed(history):
    paths = pathspecs()
    for run in history:
        sha = run["head_sha"]
        if not changed(sha, paths):
            print(f"nothing to deploy: {sha} covers these files ({run['conclusion'] or 'pending'})")
            return False
        if run["conclusion"] == "success":
            print(f"would dispatch Deploy on main: deployed files changed since {sha}")
            return True
    raise SystemExit("No successful Deploy on main found. Check history and run Deploy manually.")


if __name__ == "__main__":
    if needed(runs()):
        with open(os.environ["GITHUB_OUTPUT"], "a") as output:
            print("dispatch=true", file=output)
