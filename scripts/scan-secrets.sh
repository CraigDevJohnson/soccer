#!/usr/bin/env bash
# Scans this checkout for secrets, as the Security workflow's Secret scan does:
# every commit HEAD holds, then the working files. Findings are redacted.
set -euo pipefail
cd "$(dirname "$0")/.."

# The workflow holds the only version pin.
version=$(sed -n 's|.*/gitleaks/releases/download/\(v[0-9.]*\)/.*|\1|p' .github/workflows/security.yml)
if [ -z "$version" ]; then
  echo 'No Gitleaks version found in .github/workflows/security.yml' >&2
  exit 1
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
GOBIN="$work/bin" go install "github.com/zricethezav/gitleaks/v8@$version"

# Gitleaks reads Git's default log format. With a format.pretty of your own it
# reports 0 commits and cannot name the commit that holds a secret.
GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=format.pretty GIT_CONFIG_VALUE_0=medium \
  "$work/bin/gitleaks" git --redact --verbose --no-banner --log-opts='--full-history -m HEAD' .

# Copy what Git tracks or would add. Ignored files, such as the synthetic link
# tokens in .verify/, are never pushed.
mkdir "$work/files"
git ls-files -z --cached --others --exclude-standard |
  while IFS= read -r -d '' file; do
    [ -f "$file" ] || continue
    mkdir -p "$work/files/$(dirname "$file")"
    cp "$file" "$work/files/$file"
  done
cd "$work/files"
"$work/bin/gitleaks" dir --redact --verbose --no-banner .
