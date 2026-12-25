# Security policy

## Reporting a problem

Please do not open a public issue for a security problem. Email privacy@craigdevjohnson.com instead, and include:

- what you found, and where (a route, a workflow, or the infrastructure in `infra/`)
- how to reproduce it
- what it lets someone do

This is a hobby project that one person runs, so replies are best effort, usually within a week. A fix's pull request credits the reporter unless they ask not to be named.

## If a secret is committed

This repository is public, so treat a pushed secret as read the moment it lands, even if the push was undone.

1. **Rotate it first.** Revoke or replace the credential where it was issued. Deleting the commit does not make it safe again.
2. **Check for use.** Look through that service's logs, such as CloudTrail for an AWS key, from the time of the push.
3. **Remove it.** Take it out of the code in a pull request, so `Secret scan` passes on the working files.
4. **Clean the history.** The scan reads every commit, so it keeps failing until the secret is gone from them. Craig decides whether to rewrite `main`, because that breaks every clone and open pull request. [GitHub's guide](https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/removing-sensitive-data-from-a-repository) covers the rewrite and the copies GitHub keeps. If history stays, allow only the revoked value in `.gitleaks.toml`.

If it was never pushed, amend or drop the commit, then rotate the credential if anything else could have read it.

## What is supported

Only what runs from `main`. The backend deploys from `main`, so there are no older releases to patch.

## Scope

This repository's Go code, its GitHub Actions workflows, and its OpenTofu. The site, sign-in and Member access are [The Lobby](https://github.com/CraigDevJohnson/the-lobby)'s; the same address takes reports about them. The league's own schedule service belongs to Let's Play Soccer, not to this project.
