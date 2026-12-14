"""Report a newer stable patch without changing the toolchain used for builds."""

import json
import re
from http.client import HTTPException
from pathlib import Path
from urllib.request import urlopen


def check(pin, releases):
    minor, patch = pin.rsplit(".", 1)
    pattern = re.compile(r"go" + re.escape(minor) + r"\.(\d+)")
    patches = [
        int(match[1]) for release in releases
        if isinstance(release, dict) and release.get("stable") is True
        and (match := pattern.fullmatch(str(release.get("version"))))
    ]
    latest = max(patches, default=None)
    if latest is None:
        print(f"::warning::No stable Go {minor} patch in the feed. Check support for this minor.")
    elif latest > int(patch):
        raise SystemExit(f"::error file=go.mod::Go {pin} is behind. Update go.mod to {minor}.{latest}.")
    else:
        print(f"Go {pin} is up to date for {minor}.")


def main():
    pin = re.search(r"^go[ \t]+(\d+\.\d+\.\d+)\b", Path("go.mod").read_text(), re.M)
    if not pin:
        raise SystemExit("Expected a pinned Go patch in go.mod")
    try:
        with urlopen("https://go.dev/dl/?mode=json", timeout=20) as feed:
            releases = json.load(feed)
        if not isinstance(releases, list):
            raise ValueError("unexpected feed format")
    except (OSError, HTTPException, ValueError):
        print("::warning::Could not read the go.dev release feed. Go patch check skipped.")
        return
    check(pin[1], releases)


if __name__ == "__main__":
    main()
