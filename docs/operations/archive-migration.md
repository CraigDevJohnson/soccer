# Move the Boise archive and run its refresh jobs

SQLite remains the sporting record. A generation contains a database, its referenced sanitized evidence, two coverage reports and a manifest. Once deployed, a separate Arm Lambda runs the collector with private S3 storage in `us-west-2`. The calendar Lambda's role can read one file there, the [last known games](#the-last-known-games).

## Decision on 2026-12-21

For [#77](https://github.com/CraigDevJohnson/soccer/issues/77), we chose **option A**. Run the Python collector daily in AWS so the archive stays current even when the Mac is off. Keep verified generations private. The Lobby can later read the latest verified generation to publish official standings, results and statistics. Show when each division was last checked and keep official standings separate from statistics calculated from scores.

The [December 15 backup](boise-collector-local-setup.md#off-mac-copy) gives us a recovery copy. A weekly manual refresh can miss changes in the standings between runs. Uploading daily snapshots from the Mac would still depend on that computer being available.

The [production rollout](https://github.com/CraigDevJohnson/soccer/issues/101) depends on three changes.

- Verify the [Python client](https://github.com/CraigDevJohnson/soccer/issues/98) in the CLI and worker against the [request and recovery contract](../research/bruno-collector-bridge.md).
- [Test conditional S3 writes](https://github.com/CraigDevJohnson/soccer/issues/99). A conflicting write or failed readback must leave the previous verified generation available.
- [Verify the daily request budget](https://github.com/CraigDevJohnson/soccer/issues/100). The [December 2 to 15 refresh on the Mac](../../README.md#what-the-archive-shows) needed at least 140 requests for 14 dates, one catalog and 125 divisions. It stopped at 100 with 40 divisions pending. The [new daily budget](#check-a-daily-refresh) covers this workload with ten attempts to spare.

### Changed on 2026-12-24

For [the-lobby#342](https://github.com/CraigDevJohnson/the-lobby/issues/342), Craig decided that Let's Plan Soccer may show games from the archive while the league is down. The page always gives the date they were last checked and shows none whose division was last checked more than seven days ago. Downloads, calendar links and calendar updates never use them. Generations stay private. After each verified refresh the worker writes a [separate small file](#the-last-known-games) for the calendar backend to read ([#114](https://github.com/CraigDevJohnson/soccer/issues/114)). It is current only while the daily worker runs in production.

### What still needs approval

Neither decision authorizes spending, deployment, data transfer, live collection or scheduling. Obtain the approvals below before each live step.

## Freeze and restore a local generation

The November 25 rehearsal used installed release `bc6681aedf0cbac9e98bd377a706f2630ea05753`. Its last collection was November 11. It contained 93,250 games, 23,174 registrations and 10,005 snapshots backed by 10,004 distinct evidence files. The 23 invalid dates and two failed divisions remain in the ledger. The archive covers 6,136 verified dates out of 6,159 requested. The source's all-time coverage is unknown.

Use an owner-private directory outside Git. Set `release` to the full commit of the collector that produced the source. The export takes the collector lock, backs up SQLite, checks all tables, rebuilds the reports for comparison and packages only the referenced files. It refuses a busy writer. A new private restore verifies the evidence, identity, row hashes, integrity and foreign keys.

```sh
install_dir="$HOME/Library/Application Support/LPS Boise Collector"
release=$(basename "$(readlink "$install_dir/current")")
task archive:export -- --data-dir "$install_dir/data/boise-history" --output "$install_dir/generations" --release "$release"
task archive:verify -- --manifest "$install_dir/generations/$generation/manifest.json"
task archive:restore -- --manifest "$install_dir/generations/$generation/manifest.json" --output "$restore_dir"
```

Set `generation` to the directory name printed by export and `restore_dir` to a new directory. Keep the original and an independent verified local copy. The rehearsal bundle was 39,553,015 bytes compressed. Its SHA-256 was `28ccf021480acc51a7cc44260125a916206cdda536fe48b25600c3ee39a4db9d`. The 17 restored tables matched all source rows including their identifiers. A later collection produces a different generation. Re-export the final frozen dataset at cutover.

The Mac writer has been frozen since 2026-12-24 for the handoff. Its launcher is not executable and `data/boise-history` is read-only, so the collector stops at its own lock before any request. The export and the explorer only read the dataset and still work. The final export that day printed generation `22f8760ee3236d33e0b8c7d5bce748e2d125a13c57906b947cf65ffb2d3c8d7f`. That is the generation rehearsed in dev, because nothing was collected in between. Its bundle is 40,083,435 bytes with SHA-256 `4dd42cb24cb8c847ed9c18e3d3c5e48ac985c3d89251a2e8b0919433782a4526`. A new private restore matched the source in all 10,144 evidence files, both reports and 17 tables with 458,516 rows.

To undo the freeze, restore the owner's write permission on `data/boise-history` and the execute permission on `bin/lps-boise-collector`. Do that only after an operator has chosen the Mac as the one authoritative copy.

## Bootstrap dev on an approved plan

1. Land reviewed source through the repository's normal process. Configure the GitHub environments `archive-image-dev`, `archive-import-dev`, `archive-infra-dev`, `archive-run-dev` and `archive-activation-dev` to accept only `main`. Require Craig's approval for import, collection and activation. Restrict the corresponding production environments, `archive-infra-plan-prod` and `archive-recovery-prod`, to `main` before creating their roles. The plan-only role previews changes before approval. Require Craig’s review on the production environments that publish images, apply infrastructure, import, invoke or activate the worker. The OIDC trust includes the repository and owner IDs. A branch rule on each environment is part of that trust.
2. Use the archive root and its own state key. With the workloads profile selected, run `task archive:infra:init ENV=dev` and `task archive:infra:plan ENV=dev`. Review resource names, role trust, S3 policy, image repository and plan totals. The initial committed inputs create the storage and delivery roles. Craig must approve this exact plan before `task archive:infra:apply ENV=dev`. A cloud thread may run these approved infrastructure steps. See the [deployment rules](deploy.md).
3. Dispatch **Soccer archive**, operation `image`, target `dev`, on the reviewed `main` revision. The job publishes a single-platform Arm image tagged with the source SHA. Inspect the image scan and record its digest. Commit that digest as `image_digest` in the environment’s archive tfvars. OpenTofu uses this value both to update the worker and to recreate it. Removing it proposes worker removal. Review and approve the first worker/role plan before applying. A new deployment starts with collection off and a disabled schedule.
4. For the **one-time Mac transfer**, obtain Craig's approval of the generation, destination, short-lived importer and exception to the owning AWS foundation's manual data-write rule (G3). Record that exception in the foundation repository and [this runbook](#approved-one-time-transfers) before running the upload. Include `staging_access = { principal_arn = "<exact Identity Center role ARN>", generation = "<64 hex>" }` in the reviewed archive role plan. First bootstrap and staging access can share an approved plan. Remove the temporary trust through a reviewed role change after verification.
5. On the Mac, assume the resulting environment-specific `stage` role through a short-lived Identity Center profile. Set `AWS_PROFILE` to that role profile. Run `task archive:stage -- --environment dev --account "$workloads_account" --manifest "$manifest"`. The role can read and conditionally create the two approved files in that generation's staging prefix. The command checks checksums and reads both objects back.
6. Dispatch **Soccer archive**, operation `import`, target `dev`, with the generation ID. It downloads both staged files, restores and verifies the complete archive, creates the immutable generation files and reads them back. It creates `control/active.json` only after verification. Repeating that first import is safe. A different active pointer stops the import. Dispatch `verify` to restore the generation selected by the active pointer and report the result without publishing any archive contents.
7. For later releases, finish active and queued jobs and close the collection gate. Publish the dev image with the `image` operation. Review and merge its digest in `infra/environments/archive-dev.tfvars`. Once dev runs that digest, dispatch `image` for production. This copies the running dev image into the production registry under an immutable verified tag. Review and merge the same digest in `infra/environments/archive-prod.tfvars` and approve the production plan. Keep the verified image in the registry for future recreation or rollback.

After an environment's approved bootstrap and first worker apply, set its GitHub repository variable `ARCHIVE_INFRA_DEV_READY` or `ARCHIVE_INFRA_PROD_READY` to `true`. Subsequent infrastructure changes on `main` use the archive workflow. Review the production plan summary before approving its environment. The apply job checks that its new plan matches the reviewed changes. A stale preview requires a new run. Applies share a queue with activation to protect the scheduler state. If an approval is holding an urgent stop, reject the pending deployment, then run activation in `off` mode. First applies, role changes, replacements and removals still require a specific administrator-reviewed plan.

AWS application data never enters Git, a workflow artifact or a browser. A restore runs in private temporary storage. S3 blocks public access, rejects insecure transport, requires conditional writes, uses SSE-S3 and retains object versions. Job, import and image roles have separate permissions. A job role cannot change collection settings, delete evidence or invoke the calendar backend. Access to the buckets and workflow environments is administrative.

## Approved one-time transfers

Each upload from the Mac is a manual data write. The AWS foundation's rule G3 allows one only where its design lists it. Craig approves each upload, and [the foundation's design](https://github.com/CraigDevJohnson/aws-setup/blob/main/aws-design.md#65-soccer-backend-repo-soccer) records the same exception.

| Environment | Approved | Generation | Created once and read back | Temporary access |
|---|---|---|---|---|
| dev | 2026-12-24 | `22f8760ee3236d33e0b8c7d5bce748e2d125a13c57906b947cf65ffb2d3c8d7f` | `archive.tar.gz` and `manifest.json` under `staging/<generation>/` in `soccer-archive-dev-793680745829` | `soccer-archive-dev-stage`, which only Craig's workloads administrator session could assume. The archive inputs stopped naming it on 2026-12-24, after the import was verified. A reviewed role change removes it. |
| prod | 2026-12-24 | `22f8760ee3236d33e0b8c7d5bce748e2d125a13c57906b947cf65ffb2d3c8d7f` | `archive.tar.gz` and `manifest.json` under `staging/<generation>/` in `soccer-archive-prod-793680745829` | `soccer-archive-prod-stage`, which only Craig's workloads administrator session could assume. The archive inputs stopped naming it on 2026-12-25, after the import and its recovery copy were verified. A reviewed role change removes it. |

The dev upload ran on 2026-12-24. [Run 51695327112](https://github.com/CraigDevJohnson/soccer/actions/runs/51695327112) imported the generation, and [run 51695980055](https://github.com/CraigDevJohnson/soccer/actions/runs/51695980055) restored and verified it. Its receipt shows 10,144 evidence files and 17 tables with 458,516 rows, the same totals as the export on the Mac. The staged copy stays in the bucket. No archive role can delete an object there.

The production upload ran on 2026-12-24. It is the same generation, exported again from the frozen Mac. On 2026-12-25, [run 51743284849](https://github.com/CraigDevJohnson/soccer/actions/runs/51743284849) imported it, [run 51744330549](https://github.com/CraigDevJohnson/soccer/actions/runs/51744330549) restored and verified it, and [run 51744827739](https://github.com/CraigDevJohnson/soccer/actions/runs/51744827739) verified its replica in the recovery bucket. Each receipt shows 10,144 evidence files and 17 tables with 458,516 rows, the same totals as the export on the Mac. The staged copy stays in the bucket. No archive role can delete an object there.

## Run one bounded refresh

Coordinate the sole live writer before any job. Stop local collection, check that the latest job is terminal and record any provider backoff. Disable every local launch path, export under the exporter's own lock, then keep the Mac writer disabled through authority transfer. An independently held exclusive lock makes export refuse. If the handoff is interrupted, keep collection off until an operator chooses one authoritative copy.

Dispatch **Soccer archive activation** on `main`. Mode `off` closes the request gate. Mode `manual` allows explicit jobs. Mode `daily` is production-only. In production, activation also sets the daily schedule: `daily` enables it, and `off` and `manual` disable it ([stop and restart](#stop-and-restart-daily-collection)). Shutting off collection prevents further requests at the next gate check. Allow an already-started request to finish. Before enabling a writer, activation checks that the other environment is off, its job is idle or finished, and its provider backoff has elapsed. An unreadable peer or a queued daily job blocks the switch. Keep the Mac writer stopped independently.

Dispatch **Soccer archive**, operation `run`, with a JSON job. Each job has one end date, up to 28 inclusive dates, the upcoming catalog and discovered divisions. A new manual job must advance the latest admitted date. Repeat the current request with the same date, window and initial budget to continue it. The initial manual budget is 1 to 100 upstream attempts. Each approved extension adds 1 to 100 attempts to that job. The worker reserves each attempt before HTTP, including retries. It retains sanitized outcomes and provider backoff before issuing another request.

| Job input | Result |
| --- | --- |
| `{"operation":"status"}` | Read safe checkpoint status without contacting the league |
| `{"operation":"refresh","through":"2026-11-25","days":1,"budget":3}` | Submit a dated job or continue that same job |
| `{"operation":"resume"}` | Continue the unfinished job with its remaining budget |
| `{"operation":"resume","job":"refresh-2026-11-25","request_id":"extension-1","additional_budget":5}` | Extend an exhausted job once for that ID |
| `{"operation":"resume","job":"refresh-2026-11-25","retry_blocked_attempt":3}` | After diagnosis, retry that specific blocked attempt, subject to remaining budget and backoff |
| `{"operation":"retire","job":"refresh-2026-11-25"}` | Finish the named job, publishing accepted observations and recording unfinished resources as gaps without another upstream request |

`completed_with_gaps` retains unavailable records. A job paused for budget can receive an explicit extension or be retired. Retirement works with collection off and preserves the job’s spent budget and provider backoff. The result reports `retired` and each unfinished member records an `operator_retired` gap. An interrupted attempt still counts. A provider authentication refusal stops work for operator review. The worker uses the same Python client and fixed public Boise endpoints as the CLI. Only one invocation runs at a time. On retry it restores the base generation and replays the job's S3 journal in order. Publication verifies stored bytes before conditionally advancing the active pointer. A conflicting pointer requires reconciliation.

The worker queues overlapping dates in `queued_daily` and processes them in date order. A new manual job cannot replace the daily job for the same date. Existing jobs keep their original budgets and identities across an upgrade.

Keep dev collection off throughout cutover. Exercise the worker against loopback fixtures, then use `import` and `verify` in dev to rehearse the transfer. With the Mac writer frozen, stage the final Mac generation using the approved production staging role. Run `import`, `verify` and `verify-recovery` in production and confirm they report that generation ID.

Run the first live trial in production so its observations become part of the authoritative archive. Set production to `manual`, approve a dated refresh with a small request budget, and inspect its observations, gaps, request count, runtime and peak memory. Restore that published generation through `verify-recovery`.

Review the trial, cost and request budget before approving `daily`. The schedule targets 04:00 America/Boise for the previous 13 dates, the current date and the upcoming catalog. Confirm that consecutive scheduled dates advance the active generation without manual extensions.

## Check a daily refresh

Each new scheduled job reserves up to **150 attempts**. One catalog, 14 dates and 125 divisions use 140, leaving ten for additional divisions or retries. Divisions [between registration and their first game](#the-last-known-games) are asked for only within those 140. A duplicate trigger adds no allowance. One invocation can work on two dates, so two full daily budgets allow up to 300 attempts. Requests run one at a time with at least one second between them. A deadline or provider backoff can stop the invocation sooner.

1. In **Soccer archive**, choose `run` with `{"operation":"status"}`. Check the job summary for `job`, `status`, `spent`, `budget` and `queued_daily`. A successful workflow can still report `paused_budget`.
2. At a pause, the previous generation stays active. Check `base_generation` and `base_snapshot_as_of`. The worker derives `base_age_seconds` from the verified manifest’s `snapshot_as_of` timestamp at each status read. This measures archive age, which can differ from the age of individual standings. If the age is unknown, `base_age_unknown` gives the reason. An older checkpoint can show `not_recorded`, an empty baseline `empty_archive` and a timestamp ahead of the worker clock `clock_skew`.
3. Wait until `next_request_at` and investigate any interrupted attempt. A plain `resume` cannot increase the budget. With approval, use the [extension or retirement input](#run-one-bounded-refresh) with the exact returned `job`. Reuse the same `request_id` when retrying an extension. After completion, use `resume` with collection enabled if dates remain queued.
4. For `completed` or `completed_with_gaps`, compare the returned `generation` with the ID restored by the `verify` operation. In production, also [verify recovery](#verify-the-independent-production-copy). Check `gaps` before relying on the latest standings.

In a private restore of that generation, check each division in the latest job. Keep the output private. A skipped division can retain an older successful fetch. A null time means no successful fetch on record.

```sh
sqlite3 -readonly -csv -header "$restore_dir/collector.sqlite3" <<'SQL'
SELECT j.job_id, j.key AS division, j.status, j.skip_reason,
       datetime(r.last_success_at, 'unixepoch') AS last_success_utc
FROM refresh_job_resources AS j
JOIN resources AS r USING (kind, key)
WHERE j.job_id = (SELECT id FROM refresh_jobs ORDER BY rowid DESC LIMIT 1)
  AND j.kind = 'division'
ORDER BY j.status, j.key;
SQL
```

## The last known games

After it selects a new generation, the worker writes `control/last-known-games.json` from that generation: the coming games, the Teams that play in them, and each Team's own division with the time the league last answered for it. A division that failed keeps its earlier time and games, except a game that another Team's division has listed or dropped since. A refresh that pauses or fails leaves the file as it was. If an invocation ends before the write, the next one finishes it.

The [calendar backend](../../README.md#last-known-games) may read this one object and nothing else in the bucket. The object is limited to 1 MiB, and a full Session is about 0.3 MiB. If it would be larger, the worker keeps the old file, finishes the job and writes an `archive_attention` line with the reason `last_known_games`.

The league's catalog drops a division when its registration closes, up to five weeks before its first game. Each job therefore also asks for divisions with a coming game on the newest lists, and for divisions that have not started to play and were in the catalog in the last six weeks. They take only the requests left below the job's budget less ten, soonest game first. The ten stay free for retries and newly named divisions. A job admitted before this rule keeps its scope. A worker image without the rule cannot continue a job admitted with it, so change images only while no job is unfinished.

The first file appears after the first refresh by a worker image that has this code. An import does not write one.

## Verify the independent production copy

The first production plan configures S3 replication to `soccer-archive-prod-recovery-<account>` in Oregon. Apply and verify the replication configuration before the first production import. S3 copies new versions under `generations/`, `journal/` and `control/`. It excludes staging data and operating settings. The recovery bucket blocks public access, retains versions and accepts replica writes from the S3 replication role. The archive worker and import role cannot change recovery data. Same-region storage protects this archive against deletion and corruption. Regional disaster recovery is outside the account's stated backup objective.

After a verified publication, dispatch **Soccer archive**, operation `verify-recovery`, target `prod`. Replication is asynchronous. Wait for completion and retry a pending verification. Check that the independently restored generation matches the selected primary generation. When recovering an unfinished job, also reconcile journal and checkpoint versions through its last charged attempt. A successful baseline restore alone cannot prove that newer in-flight work was replicated. S3 live replication starts with new eligible writes. Any older objects require a separately approved reconciliation. [AWS S3 replication](https://docs.aws.amazon.com/AmazonS3/latest/userguide/replication.html)

## Stop and restart daily collection

In production, activation sets two things: the collection mode, which the worker checks before every league request, and the schedule `refresh` in the group `soccer-archive-prod`. Each run below waits for Craig's review.

1. To stop, dispatch **Soccer archive activation** on `main` with target `prod` and mode `off`. The run's summary reads `{"environment": "prod", "mode": "off", "daily_schedule_enabled": false}`. A stop does not check the other environment. It closes the gate before it disables the schedule, so a run that fails partway is safe to dispatch again. A waiting infrastructure apply holds the same queue, so [reject it first](#bootstrap-dev-on-an-approved-plan).
2. Check the schedule with a read-only profile. Its state is `DISABLED`.

   ```sh
   aws scheduler get-schedule --region us-west-2 --group-name soccer-archive-prod --name refresh --query State --output text
   ```

3. Check the worker. In **Soccer archive**, choose `run` with `{"operation":"resume"}`. While collection is off, the summary reads `{"status":"collection_disabled"}` and the worker writes nothing. With collection on, the same input continues an unfinished job, so use it only after a stop.
4. Read the last job with `{"operation":"status"}`. It answers in every mode, from the checkpoint alone. The summary gives the `job`, its `status`, `spent`, `budget`, `generation` and `gaps`.
5. To start again, dispatch **Soccer archive activation** with target `prod` and mode `daily`. It checks the other environment first, as for [any writer](#run-one-bounded-refresh). The summary reads `{"environment": "prod", "mode": "daily", "daily_schedule_enabled": true}`, and the schedule is `ENABLED` with the definition in `infra/archive/daily.json`.
6. The next scheduled run starts by itself at 04:00 America/Boise. [Check it](#check-a-daily-refresh) like any daily refresh. It fetches the previous 13 dates and the current date, so it also covers the dates of a stop that lasted up to 13 days.

A run's summary is on its page in GitHub only. The job log and the API do not carry it.

This procedure ran in production on 2026-12-27 for [#101](https://github.com/CraigDevJohnson/soccer/issues/101). Collection was off for four minutes. Each activation job ran for under 20 seconds. The two worker calls took under a second each and wrote nothing. The only objects written were two versions of the collection setting. The next scheduled run, on 2026-12-28, published a new generation by itself, and `verify-recovery` verified its recovery copy.

## Recover after an interruption

For an interrupted invocation, query status and inspect the job's charged attempts and next eligible time. Use `resume` after that time. A lost response remains an interrupted attempt. Check the provider's status before authorizing another request. Known invalid dates and missing scores stay visible.

For a suspected bad generation, [turn collection off](#stop-and-restart-daily-collection). Keep the active pointer, worker checkpoint, settings, immutable journal and generation versions. Restore the selected generation in an independent directory or a separate approved recovery deployment. Compare identities, evidence, report hashes and accepted attempts after that generation. The import role cannot overwrite the active pointer. A live rollback or deliberate writer change needs a reviewed recovery plan that reconciles later accepted observations and the job checkpoint together. Keep the Mac recovery copy until a hosted restore has been demonstrated.

## Check worker memory

The raw Lambda result of a refresh, resume, retirement or scheduled invocation includes `peak_rss_kib`. Divide by 1,024 to get MiB. The worker reads its own peak resident memory with `getrusage` before it returns. This covers the lifetime of the process. If Lambda reuses the process, the peak can come from an earlier invocation. A worker killed before it returns has no result.

The **Soccer archive** workflow reads the result into `job-result.json` and omits this field from its summary. A `status` request reads the checkpoint, which stores no memory sample. Neither coverage report includes the sample.

Check Lambda's **Max Memory Used** and duration separately. An offline container's `memory.peak` includes file cache. Lambda reported 2,031 MB during the December 25 trial, while the old worker process peaked at about 1,310 MiB offline on the same generation.

The report checks all evidence one snapshot at a time. Comparisons use only the latest successful snapshots. New dates, divisions and games can still increase memory use, as can the warnings and failures the reports must list. Verification time, temporary disk use and bundle size still grow with the full history.

To repeat the [offline check for #127](https://github.com/CraigDevJohnson/soccer/issues/127), use a private restore and the Arm base image pinned in `Dockerfile.archive`. Replay sanitized responses for the same resources in a disposable copy. Start a fresh container for each measurement with networking and swap off. In one process, run `restore_generation` twice, then `write_report`, `export_generation` and `last_known.document`. Record process `VmHWM` and container `memory.peak` separately. Compare both report files from the old and new writers at the same timestamp for each dataset.

## Estimate the bill before enabling the schedule

The worker has 3,008 MB, the most AWS allows a function in this account. On 2026-12-25 it refused 4,096 MB. A higher limit needs a request to AWS Support.

In Oregon, 3,008 MB of Arm Lambda for ten minutes a day for 30 days costs about **$0.71/month** before credits. One compressed 39.6 MB baseline costs under **$0.001/month** in S3 Standard. Retaining one new bundle of that size daily adds about 1.1 GiB each month, increasing the monthly storage rate by about **$0.03** per month of accumulated history. Actual growth depends on new evidence. Immutable generations and journals have no automatic expiry. Superseded control versions expire after 30 days. [Oregon Lambda rates](https://pricing.us-east-1.amazonaws.com/offers/v1.0/aws/AWSLambda/current/us-west-2/index.json) · [Oregon S3 rates](https://pricing.us-east-1.amazonaws.com/offers/v1.0/aws/AmazonS3/current/us-west-2/index.json)

At list rates, four standard production alarms add about $0.40/month. One active custom attention metric can add $0.30/month. With 1 GiB of image storage at $0.10/month, those items plus the example compute total **$1.51/month** before S3, logs, dev, growth and tax. The attention alarm covers budget pauses, blocked requests and uncertain interruptions. The other alarms cover runtime errors and dropped delivery. Check the active generation to establish freshness. Production also pays for replica storage and replica PUTs. Replicating one 39.6 MB generation per day adds another $0.03 per month of accumulated storage at this size. Same-region replication adds no cross-region transfer charge. The protected workflows start no always-on compute. The organization budget sends alerts and does not cap the bill. A network-isolated Arm container limited to 2 GiB and 1.15 CPUs ran a two-request fixture job against a disposable copy of the real baseline in 76.7 seconds. The new version preserved all 93,250 games and restored with two additional snapshots. Check the first daily runs' duration and peak memory, and AWS billing for the resulting usage. [ECR pricing](https://aws.amazon.com/ecr/pricing/) · [CloudWatch pricing](https://aws.amazon.com/cloudwatch/pricing/)

The private Lobby query workspace and visitor displays remain later projects. This migration provides the dataset and jobs that those projects will use.
