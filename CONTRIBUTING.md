# Contributing

Let's Plan Soccer's backend is a small hobby project that Craig Johnson runs. Issues and pull requests are welcome.

## Before you start

- The page people use, sign-in and Member access belong to [The Lobby](https://github.com/CraigDevJohnson/the-lobby). This repository is only the backend the site calls.
- The README is the specification: it says what each route does and why. A pull request that changes what the backend does updates the README too.
- For anything larger than a small fix, open an issue first (bug report, feature request or question) so the shape can be agreed before the work.

## Working on it

To run the server, install the Go version in [go.mod](go.mod) and [Task](https://taskfile.dev). Use Python 3.11 or newer for `task collector:test`. For `task ci`, also install OpenTofu 1.13 and Node.js 24 or newer. Only `task explorer:check` uses Node.js. `task lint` needs ShellCheck, hadolint, TFLint and Trivy; the [Security workflow](.github/workflows/security.yml) names the versions CI uses.

```sh
task run      # serve on http://127.0.0.1:8081
task ci       # secret scan, gofmt, vet, Go and collector tests, govulncheck, and offline OpenTofu checks
task lint     # ShellCheck, hadolint, TFLint and Trivy, as CI runs them
task lambda   # build dist/soccer.zip, as CI and the deploy do
```

A bug fix starts with a test that fails without it.

## Pull requests

- Branch from `main` and keep each pull request to one topic.
- The `main` ruleset requires seven checks. Codex also reviews each pull request.
  - [CI](.github/workflows/ci.yml) runs `Go`, `Infrastructure`, `Collector (Python 3.11)`, `Collector (Python 3.15)` and `Archive worker image`.
  - [Security](.github/workflows/security.yml) runs `Secret scan` and `Workflow security` on pull requests.
- Security also runs `Go vulnerabilities` (govulncheck, which fails only on a vulnerability the code can reach) and `Scripts and infrastructure` (`task lint`). Both report without blocking a merge until the ruleset requires them. Record an accepted Trivy finding in `.trivyignore.yaml` with its file and reason.
- `task secrets` scans with the Gitleaks version that the Security workflow pins. If it flags text that is not a secret, allow that exact text in `.gitleaks.toml`, never a whole file.
- The separate [Session link proof](.github/workflows/verify-soccer.yml) runs on pull requests and pushes to `main` that change `cmd/`, `internal/`, `go.mod`, `go.sum`, the `verify-soccer` skill, the proof script or its workflow. It is optional for merging.
- Merge with Squash and merge. A push to `main` that changes deployed files normally starts `Deploy`. For auto-merged Dependabot updates, the next daily [Deploy catch-up](docs/operations/deploy.md#catching-up-after-auto-merges) starts any missing deployment. Dev goes first and production waits for Craig's approval. Docs alone deploy nothing.
- A pull request that changes what the backend does, or how it is deployed, adds a line to [CHANGELOG.md](CHANGELOG.md) under the day's date. Dependency updates are left out.
- Never commit secrets, state, plans, or tfvars outside `infra/environments/`. The `.gitignore` keeps most of them out.
- GitHub Actions are pinned to a commit SHA with the version in a comment. Dependabot checks the Actions, the Go modules, the OpenTofu providers and the archive worker's pinned Python base image weekly, and updates an Action's SHA and comment together. Minor and patch updates merge on their own once the required checks pass (`.github/workflows/dependabot-auto-merge.yml`); major updates, minor updates of a 0.x dependency, and every GitHub Actions update wait for Craig's review.
- The weekly and manual `Security` runs check the `go` line in `go.mod` against [Go releases](https://go.dev/dl/?mode=json). If the Go patch job reports a newer stable patch for the same minor version, raise the pin in a pull request. An unreadable feed or missing minor version gives a warning. Pull requests and pushes skip the live check.

Run `python3 scripts/test_maintenance.py` from the checkout to check both decisions offline with Git, Python 3.11+ and Ruby's built-in YAML reader.

## Check Session links locally

Run `scripts/verify-session-link.sh` from the repository root with Go and Python 3.11 or newer. The script starts a fresh backend and a local league stand-in. It checks that an unticked game disappears from the calendar and an end-of-Session notice links to the correct page. It also checks log privacy and stops both servers.

The two `EXPECTED FAIL` lines confirm that the default calendar still includes the game. A successful run ends with `proof: whole`. On failure, GitHub Actions attaches the run's `.verify/<run id>/` files for seven days. Start with `summary.txt` and `checks.log`. Keep the synthetic link tokens in the step files out of reports.

## Commit messages

Commit subjects and pull request titles use [Conventional Commits](https://www.conventionalcommits.org/): a type, an optional scope, then one short summary in the imperative that says what changes, written for someone who has not read the code, for example `fix(calendar): keep the event description in the league's Home vs Away order`. The types are `feat`, `fix`, `docs`, `refactor`, `test`, `build`, `ci` and `chore`. When the reason is not obvious, the body says why.

## Labels

| Label | Meaning |
|---|---|
| `bug`, `enhancement`, `question` | What kind of issue it is; the issue forms set these |
| `documentation` | The README or another doc is wrong or missing something; added by hand |
| `P0` | Emergency: the backend is down, loses a Team's games, or leaks something private |
| `P1` | High: breaks something people use; fix soon |
| `P2` | Medium: normal priority |
| `P3` | Low: nice to have |
| `dependencies` | Set by Dependabot on its pull requests |
| `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix` | Where an issue stands in triage ([docs/agents/triage-labels.md](docs/agents/triage-labels.md)) |

## Security

Never open a public issue for a security problem. [SECURITY.md](SECURITY.md) says how to report one.
