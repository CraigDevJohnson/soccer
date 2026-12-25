# Local Mac collector setup

The collector runs on demand on this Mac. Its launcher, versioned source, SQLite database and sanitized evidence live outside Git worktrees. Installation does not contact LPS or create a schedule.

**Frozen since 2026-12-24.** The Mac no longer collects, because the archive is moving to AWS. The launcher is not executable and the dataset is read-only, so the commands under [Run an explicit bounded collection](#run-an-explicit-bounded-collection) fail before any request. The explorer and the export, verify and restore commands still work. [The migration runbook](archive-migration.md#freeze-and-restore-a-local-generation) says how to undo the freeze and when.

## Install a verified release

Install Python 3.11 or newer, Git and Task. Run these commands from the soccer repository.

```sh
task collector:test
# Commit the verified collector changes before installation.
task collector:install
```

The installer copies the committed Python source, explorer assets and runbooks. It tests both launchers before switching `current` to the new release. It refuses uncommitted collector or runbook edits. Unrelated checkout changes are allowed and are not copied.

The default layout is:

```text
~/Library/Application Support/LPS Boise Collector/
  bin/lps-boise-collector
  bin/lps-boise-explorer
  current -> releases/<source-commit>
  releases/<source-commit>/
    scripts/boise_collect/
    docs/
    release.json
  data/boise-history/
  backups/
```

`release.json` records the commit, source file hashes and absolute path to the Python interpreter used to create the release. The installer preserves existing data and releases. Reinstalling the same revision checks and reuses its release. If validation fails, both previous launchers and the selected release stay in place. Rerun installation if the Python executable moves.

For another local destination, use `task collector:install -- --prefix /absolute/path`. The destination must be outside the source checkout. No shell profile or global executable is changed.

## Run an explicit bounded collection

The stable launcher defaults to the durable data directory:

```sh
collector="$HOME/Library/Application Support/LPS Boise Collector/bin/lps-boise-collector"
"$collector" --help
"$collector" scan --start 2010-09-26 --end 2010-09-26 --max-requests 10
"$collector" resume --max-requests 10
"$collector" report
```

The `scan` and `resume` commands above make live public API requests. Choose a cumulative request budget for each session; each invocation has its own limit. `resume` also handles other outstanding resources in the same dataset. A drained resume makes no requests. `report` works offline. Pass `--data-dir /absolute/path` to deliberately select another dataset.

The first scan creates a new dataset. The historical October dataset was not recovered. See [the operating contract](boise-collector.md) for failures, retry deadlines, refresh selection and exit codes. An exit code of 2 can mean a budget or server deadline was reached; inspect the report and ledger before deciding whether to resume.

Only one live writer should use the provider at a time. Each data directory has an independent writer lock and pacing state. The collector waits at least one second after a live request finishes before starting the next one. A provider `Retry-After` deadline can extend that delay across restarts.

## Preserve and recover data

Stop collection before making a backup. Copy the entire `data/boise-history` directory into a new dated directory under `backups`, including SQLite, evidence and reports. A backup on this Mac protects against worktree removal and accidental edits; it is not protection against loss of the Mac. Include the installation directory in the user's existing external backup process where available.

Do not edit evidence or SQLite records to hide an error. For recovery, copy a trustworthy whole-dataset backup into a separate directory, run SQLite integrity and foreign-key checks, and use `report --data-dir` to verify every evidence hash before collection resumes. Keep the current dataset intact until the backup has passed verification.

The collector retains published standings alongside calculated score audits. It does not claim all-time completeness, infer permanent team identities or reconstruct missing player records. A small successful validation is evidence that collection and recovery work for that sample, not a completed historical backfill.

## Off-Mac copy

On 2026-12-15 we restored a fresh download from private cloud storage. Both coverage reports matched the original.

- Generation ID `8d5bda7676edc40cd80c24d1c98b091e617df9098b58666caa1b787d353b92e0`
- Bundle SHA-256 `a2bf084940afa58180cd1014d7a4124c7de50578f0e4a4f654322324b36e7445`

Refresh the copy within 30 days of each collection. Keep the previous copy until the new one passes verification.

1. Stop collection and [export and verify a generation](archive-migration.md#freeze-and-restore-a-local-generation).
2. Copy `archive.tar.gz` and `manifest.json` together to private encrypted storage or a second device.
3. For cloud storage, confirm both uploads finished and download both files again. A local sync folder alone cannot prove recovery. For a second device, read both files directly from it.
4. Run `task archive:restore` with the retrieved manifest and a new output directory that does not yet exist. Run `task archive:verify` with the same manifest.
5. If both commands succeed and report the original generation ID and bundle SHA-256, update the record above. Include only the storage type, verification date and those two values. Omit account names, paths and addresses.

## Development and delivery

`task ci` also checks Go, OpenTofu and the explorer JavaScript. Only the JavaScript syntax check needs Node.js. `task lambda` still builds only the calendar API. The local collector installation does not deploy that Lambda or activate the separate portfolio archive.

Changes to the repository's `Taskfile.yaml` can trigger its existing calendar Deploy workflow when later merged to `main`. Local installation does not push, create a PR or merge. Review those delivery actions separately when requested.
