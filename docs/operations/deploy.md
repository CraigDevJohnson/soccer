# Deploying the backend

The Let's Plan Soccer page (`/soccer` in [the-lobby](https://github.com/CraigDevJohnson/the-lobby)) calls this backend through a Lambda Function URL that accepts only the site's own role, with requests the site signs (the-lobby ADR 0006). `infra/` is the OpenTofu for one such deployment, and there is one deployment per site environment: `dev` for `dev.craigdevjohnson.com` and `prod` for `craigdevjohnson.com`. Each is named for the site environment it serves, `soccer-<site_environment>-server`, because the site's permissions boundary lets its role call only backends named `*-<environment>-*`, and each has its own state, inputs and plan file. Nothing here is public: there is no API Gateway, no custom domain and no unsigned path in.

GitHub Actions deploys both. A computer is used only to test a change, and once, to make the roles GitHub signs in with.

Wherever this page says a computer, a cloud thread counts as one: a Claude Code session in a cloud container, not on Craig's computer. It has the same tools and AWS profiles, so the same `task`, `tofu` and `aws` commands apply. Its sign-in differs (step 1 of the [One-time setup](#one-time-setup)), and every approval this page asks for is still needed. Cloud threads have so far run read-only AWS calls, `tofu init` and `plan` with an administrator profile, and one approved apply; none has yet applied an IAM change, which is what `infra/bootstrap` and a first apply make. Approving production and the GitHub environment settings stay Craig's, on his phone or in any browser.

The historical archive uses its own state, roles and protected workflows. See the [archive deployment and recovery runbook](archive-migration.md).

## How a change gets deployed

**On a pull request,** [CI](../../.github/workflows/ci.yml) runs separate jobs. The Go job checks formatting, runs vet and tests, and builds the Lambda zip. Two Collector jobs run the tests on Python 3.11 and 3.15. Another job builds the archive worker image. Infrastructure runs `task infra:check` against mock providers in all three OpenTofu roots (`infra/`, `infra/bootstrap` and `infra/archive`). These jobs need no AWS credentials.

**On `main`,** a push that changes a [Deploy path](../../.github/workflows/deploy.yml) normally starts `Deploy`. These paths include the Go code, `go.mod`, `go.sum`, calendar infrastructure, `scripts/smoke.sh`, `Taskfile.yaml` and Deploy itself. Infrastructure tests, bootstrap, archive infrastructure and archive environment inputs are excluded. A change to docs alone deploys nothing.

1. **Build,** once. The Go tests run, `task lambda` makes `dist/soccer.zip`, and the zip is kept as a workflow artifact named after the commit.
2. **Deploy dev,** with no approval. The job signs in to AWS as `soccer-deployer-dev` through GitHub OIDC, runs `task infra:init` and plans with the build's zip (`task infra:plan:zip`), checks that the plan keeps the function's role ([The deploy roles](#the-deploy-roles)), then applies that exact plan (`task infra:apply`). The plan's resource lines and totals are on the run's summary page, and the full plan is in the log; the backend has no secrets, so neither shows anything private. Then `task infra:smoke` runs two checks:
   - Through the site, `https://dev.craigdevjohnson.com/soccer/link/deploy-check.ics` must answer `404` with `invalid_link`. The site only checks a token's shape, so that answer came from this backend, over the site's signed call, and the league was never asked.
   - Straight at the Function URL, an unsigned `GET /healthz` must answer `403`.
3. **Deploy production,** after Craig approves it. Only after dev succeeded. The job waits for approval, then does the same against `prod` as `soccer-deployer-prod`, with the same zip, and runs the same checks against the production site.

One build, deployed in order: what reaches production is byte for byte what ran on dev. Two deploys of the same environment never overlap; a second run waits and is never cancelled part-way through an apply. A plan or apply that finds the state locked, by a plan on a computer for example, waits up to five minutes for the lock. The same source and Go toolchain always give the same zip (the build strips paths and commit stamps, and the archive carries a fixed time and mode), so a run whose Go code did not change plans `No changes.` for the function.

To deploy `main` again without a push (after the one-time setup, or after a failed run), open Actions, choose `Deploy`, press "Run workflow" on `main`. Runs from any other branch or tag do nothing.

### Catching up after auto-merges

When Dependabot merges an update with the [workflow token](https://docs.github.com/en/actions/concepts/security/github_token), the push does not start `Deploy`. Each day at 14:17 UTC, `Deploy catch-up` checks the files selected by Deploy's push filters. If they changed on `main` since the last successful Deploy and no later run covers those changes, it starts `Deploy` on `main`. Dev runs first. Production still waits for Craig's approval.

A run waiting for approval still covers the same files after a docs-only merge. A failed, cancelled or rejected run also counts as an attempt. Investigate it and use `Deploy` by hand to retry. If no successful baseline can be found and no run covers the files, the check fails for manual investigation.

Run `Deploy catch-up` by hand for a read-only preview. It compares the selected branch with Deploy runs on `main`. Look for "would dispatch" or "nothing to deploy" in the "Compare Deploy paths" step. Only the daily run can start Deploy, and it skips the request if `main` moved during the check.

### Approving production

When a `Deploy` run reaches the production job, it pauses: GitHub emails Craig and shows "Review deployments" at the top of the run. Read dev's plan summary on the same run, then approve or reject. Production gets the same change only when it was in step with dev before this run: if an earlier run's production job was rejected or failed, production also gets that run's commits, and their changes are in that run's dev summary. A run whose commit `main` has since moved past, with newer changes to what is deployed, stops at "Check main has not moved on" in each job instead of deploying, so approving an old run, or re-running one, never rolls an environment back; the newer commit's own run deploys it. Rejecting ends the run with dev deployed and production untouched. That approval is the approved change aws-design.md G11 asks for; nobody else can give it.

### Rolling back

Revert the commit on `main` and push. The workflow builds the reverted code, deploys dev and waits for approval for production, like any other change, and `main` stays in step with what is deployed.

## What GitHub holds

No AWS keys and no secrets. Each deploy job signs in with a token GitHub issues for that one run, and each role trusts only jobs in its own environment of this repository.

| Name | Kind | What it is |
|---|---|---|
| `dev` | environment | Deployment branches: `main` only. No reviewers |
| `production` | environment | Deployment branches: `main` only. Required reviewer: Craig |
| `AWS_DEV_DEPLOYER_ROLE_ARN` | variable in `dev` | `arn:aws:iam::793680745829:role/soccer-deployer-dev` |
| `AWS_PROD_DEPLOYER_ROLE_ARN` | variable in `production` | `arn:aws:iam::793680745829:role/soccer-deployer-prod` |

Each variable is set in its environment only, never for the whole repository. GitHub creates an environment a workflow names if it does not exist yet, with no protection; such an environment has no variable, so a deploy job in it stops at its first step ("Check the environment was set up") and never signs in.

## What a deployment creates

| Resource | Name | Why |
| --- | --- | --- |
| Lambda function | `soccer-<env>-server` | The Go server from `task lambda`, `provided.al2023` on arm64, 256 MB, 10-second timeout, with `LINK_BASE_URL`, `LAST_KNOWN_BUCKET` and the optional `LEAGUE_*` settings from the README |
| Function URL | on the function | `AWS_IAM` auth; the site's `SOCCER_BACKEND_URL` |
| Two function permissions | `AllowSiteThroughFunctionUrl`, `AllowSiteInvokeThroughFunctionUrl` | `lambda:InvokeFunctionUrl` and `lambda:InvokeFunction` for the site's role alone, the second only through the URL |
| Function permission | `AllowLeagueCheckSchedule` | `lambda:InvokeFunction` for EventBridge (`events.amazonaws.com`), from the schedule rule below alone |
| Schedule rule and its target | `soccer-<env>-server-league-check` | Starts the function every 15 minutes with `{"task":"league-check"}`, which runs one [league check](../../README.md#the-league-check) |
| IAM role and inline policy | `soccer-<env>-server`, `logs` | Lambda's execution role, inside `soccer-server-boundary-<env>`; it may write its own log group, read `control/last-known-games.json` in its environment's archive bucket and nothing else |
| Log group | `/aws/lambda/soccer-<env>-server` | The code's JSON log lines, kept 30 days |
| Metric filter | `soccer-<env>-server-league-check-succeeded` | The `LeagueCheckSucceeded` metric counts log lines with `msg` set to `league_check` and `result` set to `ok`. |
| Alarm | `soccer-<env>-server-league-unavailable` | Watches `LeagueCheckSucceeded`. Two 20-minute periods in a row with no success trigger it, and a period with no data counts as one. It notifies ALARM and OK, in production only. |
| Metric filter | `soccer-<env>-server-league-unavailable` | The `LeagueUnavailable` metric counts log lines with `msg` set to `league_unavailable` (503), the requests that the league failed. No alarm watches it. |
| Metric filter and alarm | `soccer-<env>-server-internal-error` | The `InternalError` metric counts log lines with `level` set to `ERROR` (500). One match in five minutes triggers the alarm. |
| Alarm | `soccer-<env>-server-failing` | Lambda errors: a crash or a run that hit the timeout |

The inputs are committed, one file each per deployment: `infra/environments/<env>.tfvars` (the account, the site's role, where the site serves Session links, the alerts topic, the boundary and the site's cost tag) and `infra/environments/<env>.tfbackend` (the state, in the site's state bucket under `soccer/<env>/terraform.tfstate`, with the bucket's native lock file). None of it is secret, and keeping it in Git means a deploy can never undo a value only one computer knew. A change to where the site serves Session links is a change to `link_base_url` in that environment's file and a merge: the function's environment changes, nothing else.

The function grants a call to two principals: the site's role, and EventBridge for the league check's rule alone. AWS also lets a principal in the same account call the URL when its own identity policy allows `lambda:InvokeFunctionUrl` and `lambda:InvokeFunction`; the account's workload roles and the deploy roles carry neither (aws-design G7), and the administrator profile does. Unsigned requests get a 403.

The alarms notify the workloads account's existing `alerts` topic in us-west-2, which already lets CloudWatch publish and emails Craig (aws-setup `aws-design.md`, section 7). Every resource carries `project = soccer` and the tags in `tags` (aws-design G10).

## The deploy roles

`infra/bootstrap` is a second OpenTofu root, applied by hand with the administrator profile, because the roles it makes are what the workflow signs in as. Its state is `soccer/bootstrap/terraform.tfstate` in the same bucket. Per deployment it makes:

- **`soccer-deployer-<env>`,** trusted only by GitHub's OIDC token for a job in this repository's `dev` or `production` environment (the exact `aud` and `sub`; the repository uses GitHub's immutable subject, `repo:CraigDevJohnson@42454849/soccer@1412575682:environment:<name>`). Its one inline policy allows what an apply of `infra/` needs and no more: its own state key and lock file (it may list only keys under `soccer/<env>/`), the function, log group, metric filters, alarms and EventBridge rules named `soccer-<env>-*`, and the function's role, `soccer-<env>-server`. Reads are pinned to the same names wherever AWS allows it, so it cannot read another app's state or secrets; only the list of log groups and the alarms' settings, which hold none, are read account-wide. Five conditions keep the backend private and the role inside its own deployment whatever a commit says: a Function URL can only be created or changed with `AWS_IAM` auth, a call to the function can only be granted to `site-<env>-server` or to EventBridge (`events.amazonaws.com`), an EventBridge rule can only run `soccer-<env>-server`, an alarm can do nothing but notify the `alerts` topic (so an alarm on another app's metric can never stop or terminate its instance), and the function's role can only be given a policy or a boundary while it carries the boundary below, which can never be taken off. IAM has no condition on which rule a grant to EventBridge names, on what starts a rule, or on a target's dead-letter queue. In `infra/`, review the `source_arn` of any such grant, any rule with an event pattern in place of a schedule, and any dead-letter queue. IAM has no condition on what a trust policy says, so the deploy role never sets one: it cannot make the function's role, change its trust or session length, or delete it (it has no `iam:CreateRole`, `iam:UpdateAssumeRolePolicy`, `iam:UpdateRole` or `iam:DeleteRole`). A deployment's first apply, from a computer, makes the role. Each deploy job also refuses a plan that would make, replace or remove the role, or change its trust or session length, at "Check the plan keeps the function's role", before anything changes; without that step, the apply would remove what depends on the role, the function itself when a rename replaces it, before AWS refused the call. Such a commit, renaming the role for example, is planned and applied from a computer instead, with Craig's approval ([Testing on a computer](#testing-on-a-computer)); applied before the merge, it leaves the merge's `Deploy` run with `No changes.` The deploy role is named outside `soccer-<env>-*`, so it cannot change itself.
- **`soccer-server-boundary-<env>`,** the permissions boundary on the function's role: at most, write the deployment's own logs and read `control/last-known-games.json` in its archive bucket.

`task infra:check` tests all of this offline (`infra/bootstrap/tests`).

## One-time setup

Done once, before the first cloud deploy, on a computer with OpenTofu 1.13 or newer, [Task](https://taskfile.dev), the AWS CLI with the `workloads-admin` profile from aws-setup, and the GitHub CLI signed in as Craig. Only step 5 changes AWS, and it runs only after the plan in step 4 is approved (aws-design G11). The GitHub environments are set up before the roles exist, so no job outside `main` ever gets a role to sign in as. Run everything in the soccer checkout, in one terminal, on `main` after `git pull`, or, before the change that adds this setup is merged, on its branch. A `Deploy` run that starts before the setup is done stops at its first step and changes nothing; GitHub creates the `dev` environment it names without protection, and step 3 then sets it up.

1. **Sign in.**

   ```sh
   export AWS_PROFILE=workloads-admin
   aws sso login
   aws sts get-caller-identity --query Account --output text
   ```

   `aws sso login` opens the browser for the Identity Center approval and prints `Successfully logged into Start URL: …`. A cloud thread runs `aws sso login --sso-session identity-center --use-device-code` instead and posts the link and the code it prints in the thread for Craig to approve on his phone. The code lasts 10 minutes, and each thread needs its own sign-in (aws-setup `aws-design.md`, section 5.2). The last line prints `793680745829`.

2. **Check the repository's OIDC subject.**

   ```sh
   gh api repos/CraigDevJohnson/soccer/actions/oidc/customization/sub
   ```

   It prints the repository's subject settings; `use_immutable_subject` must be `true`, as it is for the-lobby, minecraft and foundry. If it is not, stop: the roles would trust a subject GitHub never issues for this repository.

3. **Make the GitHub environments.** The `dev` environment, deployable from `main` only, with its role:

   ```sh
   gh api -X PUT repos/CraigDevJohnson/soccer/environments/dev --input - <<'EOF'
   {"deployment_branch_policy": {"protected_branches": false, "custom_branch_policies": true}}
   EOF
   gh api -X POST repos/CraigDevJohnson/soccer/environments/dev/deployment-branch-policies -f name=main -f type=branch
   gh variable set AWS_DEV_DEPLOYER_ROLE_ARN --env dev --repo CraigDevJohnson/soccer --body arn:aws:iam::793680745829:role/soccer-deployer-dev
   ```

   The `production` environment, the same with Craig as its required reviewer (`42454849` is his GitHub user id):

   ```sh
   gh api -X PUT repos/CraigDevJohnson/soccer/environments/production --input - <<'EOF'
   {"reviewers": [{"type": "User", "id": 42454849}], "deployment_branch_policy": {"protected_branches": false, "custom_branch_policies": true}}
   EOF
   gh api -X POST repos/CraigDevJohnson/soccer/environments/production/deployment-branch-policies -f name=main -f type=branch
   gh variable set AWS_PROD_DEPLOYER_ROLE_ARN --env production --repo CraigDevJohnson/soccer --body arn:aws:iam::793680745829:role/soccer-deployer-prod
   ```

   Each `PUT` prints the environment as JSON, each `POST` prints `{"id":…,"node_id":…,"name":"main","type":"branch"}`, and each `gh variable set` prints `✓ Created variable … for CraigDevJohnson/soccer`. The same can be done under Settings, Environments. Then check both:

   ```sh
   gh api repos/CraigDevJohnson/soccer/environments --jq '.environments[] | {name, rules: [.protection_rules[].type]}'
   ```

   This prints `{"name":"dev","rules":["branch_policy"]}` and `{"name":"production","rules":["required_reviewers","branch_policy"]}`. Production without `required_reviewers` would deploy without asking; fix it before going on. A `Deploy` run before step 5 fails when it signs in, since the roles do not exist yet, and changes nothing.

4. **Plan the roles.**

   ```sh
   task infra:bootstrap:init
   task infra:bootstrap:plan
   ```

   The init prints `Successfully configured the backend "s3"!` and ends with `OpenTofu has been successfully initialized!`. The plan reads the account's GitHub OIDC provider, then ends in `Plan: 6 to add, 0 to change, 0 to destroy.`: `aws_iam_policy.server_boundary["dev"]` and `["prod"]`, `aws_iam_role.deployer["dev"]` and `["prod"]`, and `aws_iam_role_policy.deployer["dev"]` and `["prod"]`. Anything else is a stop condition. The plan is saved as `infra/bootstrap/bootstrap.tfplan` (gitignored).

5. **Apply** the plan you approved.

   ```sh
   task infra:bootstrap:apply
   ```

   This prints a `Creation complete` line per resource and ends with `Apply complete! Resources: 6 added, 0 changed, 0 destroyed.`, then the outputs: `deployer_role_arns` (`dev` and `prod`, `arn:aws:iam::793680745829:role/soccer-deployer-<env>`) and `server_boundary_arns`.

6. **Deploy.** Merge to `main`, or, if it is merged already, run `Deploy` by hand (Actions, `Deploy`, "Run workflow" on `main`). Dev deploys by itself; approve production when the run asks.

The first cloud deploy of each environment ships whatever `main` holds that was not applied yet. The move to Actions itself changes two things in place: the function's role goes inside its boundary (`aws_iam_role.server`), and the function's `filename` in the state becomes `../dist/soccer.zip` instead of the absolute path a computer gave (`aws_lambda_function.server`, which uploads the code again).

## Changing the deploy roles

A change to `infra/bootstrap` deploys nothing by itself. The `Deploy` workflow never applies it, because the roles it changes are the ones that workflow signs in as. After the change merges, run this on a computer signed in as in step 1 of the one-time setup, in the soccer checkout on `main` after `git pull`:

```sh
task infra:bootstrap:init
task infra:bootstrap:plan
```

The init ends with `OpenTofu has been successfully initialized!`. Read the plan: a change to what the deploy roles may do updates `aws_iam_role_policy.deployer["dev"]` and `["prod"]` in place and ends in `Plan: 0 to add, 2 to change, 0 to destroy.` Then apply it as the approved change:

```sh
task infra:bootstrap:apply
```

This ends with `Apply complete! Resources: 0 added, 2 changed, 0 destroyed.` and the same outputs as before. Then check the new policy: run `Deploy` by hand on `main` (Actions, `Deploy`, "Run workflow"). Dev plans and applies with it; with nothing else to deploy, the plan reads `No changes.` That run proves the reads a plan makes and the access to the state key and lock file: a read the policy lacks fails the plan with `AccessDenied`, naming the action, and changes nothing. Approving production checks it there too. It makes no writes, so a write the policy lacks (giving the function's role a policy or tags, passing it to Lambda, or a function, log, alarm or EventBridge rule change) shows only at the first apply that makes that call, which then stops part-way (Evidence limits). `task infra:check` asserts that the role's own calls stay granted. If the new policy breaks plans, revert the commit, then plan and apply `infra/bootstrap` again the same way.

A change to `infra/` that needs a new permission merges only after the role change is applied. Otherwise its `Deploy` run stops with `AccessDenied` part-way through dev's apply.

## Checking the alarm guard

The guard on alarms rests on `cloudwatch:AlarmActions`, which AWS describes as the actions an alarm may take when its state changes. An alarm also has OK and insufficient-data actions, and they can name the same EC2, Lambda and Systems Manager actions as its alarm actions. The `Check alarm guard` workflow tests, as `soccer-deployer-dev`, that the guard refuses those too (`scripts/check-alarm-guard.sh`). The production role has the same policy, so one run covers both.

It is not part of a deploy. Run it by hand on `main` (Actions, `Check alarm guard`, "Run workflow"), and only after Craig approves that run, because it changes AWS: every run makes a throwaway alarm, `soccer-dev-alarm-guard-check`, for the control below and deletes it at once, and if the guard does not hold, the test calls make and delete it too. The alarm watches a metric nothing publishes and treats missing data as not breaching, so it never reaches ALARM and notifies nobody. The script stops without changing anything if an alarm of that name already exists.

It makes five `PutMetricAlarm` calls. Two are controls: an alarm that notifies the `alerts` topic must be made (and is deleted again), and one whose alarm action is a decoy topic must be refused. The other three put the decoy in the OK actions, in the insufficient-data actions, and in the OK actions of an alarm with no alarm action; each must be refused. When the guard holds, the job prints three `PASS` lines and ends green. A `FAIL` line means the guard does not cover that list, so a deploy could make an alarm whose OK or insufficient-data action does anything an alarm can. `INCONCLUSIVE` means a call was refused by something other than the deploy role's policy, or the controls did not hold, so nothing was learned.

## Testing on a computer

The same tasks run on a computer with the administrator profile, to see what a change would do before it merges. Sign in as in step 1 above, then:

```sh
task infra:init             # once per checkout and after the lock file changes; ENV=prod for production
task infra:plan             # builds dist/soccer.zip and plans; ENV=prod for production
```

`task infra:init` prints `Successfully configured the backend "s3"!` and ends with `OpenTofu has been successfully initialized!`; its provider cache is `infra/.terraform.<env>` (gitignored). A cache made before the tfbackend files set `workspace_key_prefix` stops `task infra:init` with `Backend configuration changed`: delete that `infra/.terraform.<env>` folder and run `task infra:init` again. Nothing moves, because only the default workspace is used and its key is the same. `task infra:plan` prints the zip's `ls -l` line, then the plan, saved as `infra/soccer.<env>.tfplan`. A plan changes nothing; it only takes and releases the state lock. The zip's path in the state is relative to `infra/`, so a plan on a computer and one in the workflow do not differ over where the zip was built; on `main`, after a green `Deploy` run and with the Go version in `go.mod`, the zip is the same too and the plan reads `No changes.`

`task infra:init` never changes the committed `infra/.terraform.lock.hcl` (`-lockfile=readonly`), and the deployment tasks refuse to run while that file differs from the commit. Init also installs any provider the state names, and the Deploy jobs write the state, so a provider the commit did not choose stops the init with `Provider dependency changes detected`, and no plan starts it with the administrator profile. If that happens on a commit that changes no provider, the state was written outside a reviewed run: do not drop `-lockfile=readonly` as OpenTofu's message suggests, and do not plan. `TF_DATA_DIR="$PWD/infra/.terraform.dev" tofu -chdir=infra providers` starts nothing and lists that provider under "Providers required by state"; treat it as an incident. A plan also reads, with the administrator profile, every resource the state names, so a plan that would destroy something this configuration never made is the same warning: stop there. Upgrading a provider is a change of its own: `tofu -chdir=infra init -backend=false -upgrade` with a fresh `TF_DATA_DIR`, then commit the new lock file and run `task infra:init` again for each environment.

Applying from a computer (`task infra:apply`, then `task infra:smoke`) is for when GitHub Actions cannot deploy, such as a change the deploy role may not make ([The deploy roles](#the-deploy-roles)), and like any apply it needs Craig's approval of that plan first. The next `Deploy` run brings the environment back to `main` either way.

A bare `tofu` command needs the deployment's cache on its own command line, such as `TF_DATA_DIR="$PWD/infra/.terraform.dev" tofu -chdir=infra output -raw function_url`; do not `export` it, because every later bare `tofu` command in that terminal would then use that deployment's state, whichever you meant. The `task infra:*` commands set their own and are not affected. A checkout that deployed before the inputs were committed has gitignored `infra/backend.<env>.hcl` and `infra/deployment.<env>.tfvars` files; they are no longer read and can be deleted.

To call the backend yourself, sign the request with the administrator profile:

```sh
url=$(TF_DATA_DIR="$PWD/infra/.terraform.dev" tofu -chdir=infra output -raw function_url)
eval "$(aws configure export-credentials --profile workloads-admin --format env)"
curl -sS --aws-sigv4 "aws:amz:us-west-2:lambda" \
  --user "$AWS_ACCESS_KEY_ID:$AWS_SECRET_ACCESS_KEY" -H "x-amz-security-token: $AWS_SESSION_TOKEN" \
  "${url%/}/divisions" | head -c 200; echo
```

This prints the start of `{"divisions":[{"id":"…","name":"…"`: the function reached the league and read the divisions at Boise. The exported credentials expire with the SSO session.

## Removing a deployment

From a computer, as an approved change: `TF_DATA_DIR="$PWD/infra/.terraform.dev" tofu -chdir=infra plan -destroy -var-file=environments/dev.tfvars -var "package_path=../dist/soccer.zip" -out=soccer.dev.tfplan` (after `task lambda`), review, then `task infra:apply`; put `prod` in place of each `dev` and add `ENV=prod` for production. Remove that environment's deploy job and its `infra/environments` files in the same change; the next `Deploy` run would otherwise stop at "Check the plan keeps the function's role", since only a computer may make the role. Bringing a deployment back, or making a deleted `soccer-<env>-server` again, is likewise a first apply from a computer. The site stops answering `/soccer` at once; its own resources are untouched.

## Cost

Lambda stays well inside the free tier at this use. The league check adds about 2,900 short runs a month per deployment, and EventBridge lists no charge for a schedule rule. The three alarms are about $0.30 a month per deployment, and the `LeagueCheckSucceeded`, `LeagueUnavailable` and `InternalError` custom metrics up to $0.30 a month each once the account's free custom metrics are used. Logs are a few megabytes a month. IAM roles and policies cost nothing, and the Actions minutes are free for a public repository. About $2.40 a month at most for both deployments.

## Usage

The Lobby counts how often each calendar option of Let's Plan Soccer is used, and keeps the totals for about 15 months (CraigDevJohnson/the-lobby#344). Read them there with `task soccer:usage`: see [Which calendar options people use](https://github.com/CraigDevJohnson/the-lobby/blob/main/docs/pipeline.md#which-calendar-options-people-use). The Lobby's counts leave out the daily updates, which this backend's log cannot tell from a person's request. The queries below remain for this backend's own routes, its 503 share and the 30 days its log keeps.

Once a month, open CloudWatch Logs Insights in `us-west-2` with `logs:StartQuery` and `logs:GetQueryResults` permissions. Choose Logs Insights QL and `/aws/lambda/soccer-prod-server`. Set the time picker to UTC and use the same fixed 30-day range for all three queries. To check dev, use `/aws/lambda/soccer-dev-server` and the test window.

### Requests by route and status

Count each `request` line once, including health checks, deployment probes and errors. Count a 201 on `POST /links` as a new Session link and a 200 on `POST /calendar` as a file response. The Lobby also uses that route for [daily iCloud updates](https://github.com/CraigDevJohnson/the-lobby/blob/5ab1bafe6f36c9392dbc1af03d3dd94bde3b12b3/internal/soccer/daily_icloud.go#L49-L50), so file responses can exceed download clicks.

```text
filter msg = "request"
| stats count(*) as requests by route, method, status
| sort requests desc
```

### Session link fetches by client

```text
filter msg = "request" and route = "/links/{token}" and method in ["GET", "HEAD"]
| fields case(
    ua like /(?i)google[- ]calendar/, "Google Calendar",
    ua like /(?i)calendaragent|dataaccessd|calaccessd|apple calendar|^ical\b/, "Apple Calendar",
    ua like /(?i)outlook|exchange web services/, "Outlook or Exchange",
    ua like /(?i)thunderbird/, "Thunderbird",
    ua like /(?i)^curl\b/, "curl",
    "Other or unknown") as client
| stats count(*) as fetches by client, method, status
| sort fetches desc
```

The labels are hints from the user agent. Publish only aggregates, never raw user agents. For each client, add the GET and HEAD counts with status 200. Rank clients by that sum and include unknown clients in the total. Keep errors separate. The [deployment smoke test](../../scripts/smoke.sh) deliberately fetches an invalid link on dev and production and expects a 404.

### Daily fetches and 503s

```text
filter msg = "request"
| fields if(status = 503, 1, 0) as is503
| stats count(*) as requests,
    sum(if(route = "/links/{token}" and method in ["GET", "HEAD"] and status = 200, 1, 0)) as linkFetches,
    sum(is503) as unavailable, 100 * avg(is503) as pct503
  by bin(1d) as day
| sort day asc
```

### Monthly counts

Fetches and top clients count only GET and HEAD requests to `/links/{token}` that returned 200. The 503 share covers every route, including `POST /feeds` for [Member links and daily updates](../../README.md#member-links).

Sum the daily counts, including partial days. Days without requests have no row. Check the request and 503 totals against the first query and successful fetches against the second. Use N/A for any zero denominator.

- Divide total `linkFetches` by 30 for the daily average and by links created for the fetch-to-creation ratio.
- Divide successful HEADs by successful GETs and HEADs combined for the HEAD share.
- Divide total `unavailable` by total `requests` across all routes for the 503 share.

| 30 days ending (UTC) | File responses | Links created | Fetches | Fetches/day | Fetches/creation | HEAD share | Top clients | 503 share |
|---|---:|---:|---:|---:|---:|---:|---|---:|
| 2026-12-21 04:38:49 | 14 | 0 | 75 | 2.5 | N/A | 0/75 (0%) | Google Calendar (75) | 0/136 (0%) |

The first window began on 2026-11-21 at 04:38:50 UTC. Of 88 Session link requests, 75 GETs succeeded and 13 curl GETs returned 404. The last successful fetch was on December 8. Older links can still receive requests when no one creates a new link.

These counts alone cannot justify caching. The log records only the route pattern, so it cannot pair HEAD with GET or count repeat polls of one link within 15 minutes.

## Evidence limits

`task ci` runs the Go and collector tests and checks all three OpenTofu roots offline. The mocked tests cover resource names, the signed Function URL, role permissions and trust, environment settings, the league check's schedule, alarms and inputs. After [changing the deploy roles](#changing-the-deploy-roles), the next `Deploy` plan in each environment tests the AWS reads. Each write is tested when an apply first makes that call. A missing permission fails the plan or apply with `AccessDenied`, naming the action. A failed plan changes nothing. A failed apply keeps any changes already made, and the next run after the fix finishes the rest.

The [2026-10-19 alarm guard run](https://github.com/CraigDevJohnson/soccer/actions/runs/39203644379) passed. The dev deploy role rejected the decoy topic in OK and insufficient-data actions, including an OK action with no alarm action. See [Checking the alarm guard](#checking-the-alarm-guard) for the controls.

The smoke test verifies that the site reaches the backend and that the backend refuses unsigned calls. It does not contact the league.

## When an alarm fires

Each alarm names its cause.

- **`soccer-<env>-server-league-unavailable`.** No league check has succeeded for 40 minutes. One failed check does not trigger it, and two in a row do. Read the `league_check` lines in `/aws/lambda/soccer-<env>-server`. There should be one every 15 minutes.
  - **The lines say `failed`.** `err` carries the reason. The league is down, or it answers in a shape the code cannot read. Open the league's own site. If it works, the league changed an answer the code reads, and the code needs a fix. If it does not, nothing here needs fixing.
  - **There are no lines.** The check is not running. Look at the rule `soccer-<env>-server-league-check` in EventBridge and at the `failing` alarm.
- **`soccer-<env>-server-internal-error`.** The code failed. Check the log group for the alarm's five-minute window. The `ERROR` line identifies the failure, such as `panic`, `unexpected` or `render calendar`.
- **`soccer-<env>-server-failing`.** Lambda reported a crash or a timeout.

Each deployment checks the league every 15 minutes, so the league alarm does not wait for a person to ask. OK means that a check succeeded, so the league answers again. To check at once, run `go run ./cmd/soccer league-check` in the checkout. It asks the league from your computer, not from AWS. Dev and production check the same league. Production's alarm reports an outage, and dev's notifies nothing (`league_alarm_notifies` in `infra/environments/dev.tfvars`).

The first deploy of this alarm to production sends one ALARM and then an OK, because its metric starts with no data. If the check stops running and no one asks the backend, the alarm can take longer than 40 minutes. With periods missing, CloudWatch looks further back for data before it counts the missing ones.

The `LeagueUnavailable` metric shows how many requests an outage cost. Someone who may read metrics and not log lines can use it.

With permission to call `logs:TestMetricFilter`, run these samples to check the filters without changing an alarm or sending email. The first filter should match only the `league_check` line whose `result` is `ok`, the second only the `league_unavailable` line, and the third only the `ERROR` line.

```sh
for pattern in '{ $.msg = "league_check" && $.result = "ok" }' '{ $.msg = "league_unavailable" }' '{ $.level = "ERROR" }'; do
  aws logs test-metric-filter --region us-west-2 \
    --filter-pattern "$pattern" \
    --log-event-messages '{"level":"ERROR","msg":"panic"}' '{"level":"WARN","msg":"league_unavailable"}' '{"level":"INFO","msg":"league_check","result":"ok"}' '{"level":"WARN","msg":"league_check","result":"failed"}' '{"level":"INFO","msg":"request","status":200}'
done
```

Testing email delivery is a separate AWS change. With Craig's approval, `aws cloudwatch set-alarm-state --alarm-name soccer-dev-server-internal-error --state-value ALARM --state-reason test --region us-west-2` puts the dev alarm into ALARM, and CloudWatch reevaluates it on the next check. Dev's league alarm notifies nothing, so it cannot test delivery.
