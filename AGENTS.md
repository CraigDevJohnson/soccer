# AGENTS.md

Guidance for AI coding agents working in this repository.

## Start

- This is the Let's Plan Soccer backend, one Tool behind [The Lobby](https://github.com/CraigDevJohnson/the-lobby), which owns every screen and sign-in. Changes to the page belong there.
- Read `README.md` first. It is the specification: every route, the league's quirks, and the reason behind each choice. `docs/operations/deploy.md` covers deploying.
- Stack: Go with Chi, run on AWS Lambda (provided.al2023, arm64) through an adapter and as an ordinary server locally. OpenTofu in `infra/`. Every command is a Task task.
- `CONTRIBUTING.md` has the pull request, commit message and label conventions.

## Commands

- `task ci`: the secret scan, gofmt, vet, the Go and collector tests, govulncheck, and the offline OpenTofu checks. Needs no credentials, but govulncheck reads Go's vulnerability database; run it before pushing.
- `task secrets`, `task vuln`: the secret scan or govulncheck alone.
- `task lint`: ShellCheck, hadolint, TFLint and Trivy over the scripts, the archive Dockerfile and `infra/`. CI runs it; `task ci` does not.
- `task test`, `task fmt`, `task vet`: one step each.
- `task run`: serve on http://127.0.0.1:8081.
- `task lambda`: build `dist/soccer.zip`, which CI also builds.
- `task infra:check`: the offline OpenTofu checks alone (needs OpenTofu 1.13).

## Rules

- A change to what the backend does updates the README in the same pull request.
- A bug fix starts with a test that fails without it.
- Change AWS only through GitHub Actions: a merge to `main` that changes what is deployed applies dev, and production waits for Craig's approval. What `docs/operations/deploy.md` says must run from a computer (`infra/bootstrap`, a first apply, a change to the function's role, removing a deployment) runs only after Craig approves that specific plan. `tofu apply`, `destroy`, `import`, `state` and `force-unlock` always need that approval; `task infra:init` and `task infra:plan` change nothing and do not. Craig's private `aws-setup` repository (`aws-design.md`) holds the AWS guardrails.
- A step these docs say runs from a computer may run in a cloud thread instead: a Claude Code session in a cloud container, not on Craig's computer. It signs in with `aws sso login --sso-session identity-center --use-device-code` and posts the link and the code in the thread for Craig to approve on his phone (aws-setup `aws-design.md`, section 5.2). Do not ask Craig to use his own computer for a step a cloud thread can do. A cloud thread cannot do a step that needs a file only his computer holds, such as the archive migration's dataset (`docs/superpowers/plans/`). The approval rules above are unchanged.
- Logs carry the route pattern, never the path, so Session link tokens and searches stay out. No answer or log line carries a coach id.
- Nothing about a Visitor is stored; a Session link's token carries the whole choice.
- Never commit secrets, state, plans, or tfvars outside `infra/environments/`.
- A pull request that changes what the backend does, or how it is deployed, adds a line to `CHANGELOG.md` under the day's date.
- Pin a new GitHub Action to a commit SHA with its version in a comment.
- Merge pull requests with Squash and merge.

## Agent skills

### Issue tracker

Issues and specs are tracked in GitHub Issues for `CraigDevJohnson/soccer` using `gh`. See `docs/agents/issue-tracker.md`.

### Triage labels

Use the default labels: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, and `wontfix`. See `docs/agents/triage-labels.md`.

### Domain docs

Use a single-context layout with root `CONTEXT.md` and `docs/adr/`, created when needed; until then the README is the specification. See `docs/agents/domain.md`.

### Verification

After a change to `cmd/` or `internal/`, prove it in the running backend with the `verify-soccer` skill: it starts the server on a free port against a stand-in for the league, sends the requests the site sends, and keeps the proof under `.verify/`. See `.agents/skills/verify-soccer/SKILL.md`.
