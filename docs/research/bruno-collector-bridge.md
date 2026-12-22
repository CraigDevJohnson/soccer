# Boise archive request contract

## Decision on 2026-12-21

**Will automated collection still require Bruno? No.** Both the CLI and the hosted worker use `urllib` from the Python standard library. Python already manages the queue, pacing, retries and evidence. Direct requests remove the extra runtime and the scripts that passed response bytes between processes.

## Boundary

The collector selects one queued date, discovered division or upcoming catalog. It records the attempt and the next allowed request time before calling `HTTPClient.get(kind, key)`.

The client accepts the fixed public LPS origin or a loopback fixture. It constructs the path from the resource kind and key. Its [urllib opener](https://docs.python.org/3/library/urllib.request.html#urllib.request.OpenerDirector) has only HTTP and HTTPS handlers. It sends a single GET without authentication, proxies or cookies. It returns redirects to the collector without following them.

## Exact bytes and recovery

The client requests identity encoding and never decompresses the response. It reads at most 8 MiB plus one byte to detect overflow. A short transfer with an unmet content length fails even if the bytes form valid JSON. The client retains the HTTP status and `Retry-After` when a transfer fails after the headers arrive.

For a complete response, `body_sha256` identifies the original body. After validating the source and facility, the collector saves sanitized JSON. Its `evidence_sha256` can differ from the body hash. No raw response files are written.

## Required verification

Run `task collector:test`. The loopback tests cover the size boundary, exact hashes, malformed and partial bodies, refusal of redirects and authentication, both `Retry-After` forms, interruption and restart. The CLI and worker use the same client.

## Manual checks

Open `scripts/boise_collect/bruno` from the repository in Bruno. Set `baseUrl` to a loopback fixture origin without a trailing slash. Set `date` to a day in `DD-MM-YYYY` format or `divisionId` to a discovered division ID. The upcoming catalog needs only `baseUrl`.

The three request files are for manual inspection. They do not update the archive or enforce the collector's pacing and retry deadlines. Keep live collection in the collector.

## Preserved research

The October collector used Python HTTP. The November bridge ran each request through Bruno 4.4.0 to meet the requirement at the time. [Issue #98](https://github.com/CraigDevJohnson/soccer/issues/98) replaced that bridge and retained the manual requests.

The original collector is Git commit `9c0344df5590029afbad69cc9a2dea488d4eb192`. The earlier research survives at `69fdb858ab286f8250732fca9605597f1ffd66bc:docs/research/`, including `bruno-collector-capabilities.md`. Its historical datasets were not recovered. Any new live validation creates a new dataset.
