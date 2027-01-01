# Workflow evidence pilot

The [low-level design](research/lld/README.md#7-execution-order) defines the first release as a read-only investigation for one workflow. Open **Investigate** on a connected GitHub App repository. Pick a workflow and a goal. The panel works independently of the step profile, findings and existing review requests.

## Enable and roll back

Both server settings accept comma-separated workspace IDs. Empty values disable the capability. The dashboard supplies the flag and a decimal repository ID to the web client. No client build flag is needed.

1. Add an internal workspace ID to `TRIMCI_EVIDENCE_COLLECT_WORKSPACES` and restart the API. The next authorized scan or completed-run worker collects named attempts for the run IDs it observed. Existing scan pricing still applies. Public imports without an installation are outside the pilot.
2. Check the `ghapp.AttemptCollector.Collect` logs for requests, jobs, failures and partial attempts. Compare a known run with its job list. Check retry boundaries and account for every unique job before opening reads.
3. Add the same ID to `TRIMCI_EVIDENCE_WORKSPACES` and restart the API. Look for the goal selector in the workspace. Confirm that a read leaves the credit balance unchanged. Inspect the report and its supporting execution links. Open findings for the same file are shown separately so reviewers can compare targets.
4. For rollback, clear both settings and restart the API. Refresh the dashboard. The extra panel and producer are disabled and the evidence endpoint returns 404. Leave the additive tables in place. Rollback does not erase prior records.

The API runs embedded SQL migrations in filename order with a transaction lock, version record and bounded lock retries. Existing unversioned installations can apply the original idempotent schema again. The pilot stores an attempt, page receipts and parsed timing facts atomically. A repeated complete observation with changed terminal facts is quarantined until collected again. Removing and restoring a repository binding, changing visibility or switching installations invalidates prior evidence.

## Read contract

Use the normal authenticated workspace session. Get available workflow IDs from `GET /api/v1/investigation/evidence/workflows?repo_id=42`. Then request `GET /api/v1/investigation/evidence?repo_id=42&workflow_id=7&goal=feedback&days=14`. The other goals are `compute` and `failure`. Days must be between 1 and 14. The window includes the start and excludes the end, based on run creation in UTC.

- **Feedback** probes a 30-second reduction on one applicable job or timed report step. For a matrix, it selects the longest leg in each run. It preserves root starts and observed delays, recalculates every join and includes zero effects. A descriptive median requires five comparable runs. The endpoint is an observed dependency join. Required checks and actual merge impact remain unknown.
- **Compute** ranks observed job seconds by job family, outcome, definition, event and runner mix. Concurrent jobs can overlap. Earlier intervals and cancellations are separate. No dollar estimate is returned.
- **Failure** counts distinct changes with the same first visible failing job and step when known. A later successful attempt is recovery evidence. It cannot identify the root cause or prove flakiness.

Append `/jobs` to the evidence path and include the same parameters plus `snapshot_id` for trusted job and step timings. Pass `next_cursor` as `cursor` to continue. Each page contains at most 50 jobs. If evidence or access has changed, discard the page and refresh. The snapshot ID covers the actor, scope generations, window size, current revision, algorithm version and selected facts.

Reads perform no GitHub requests, model calls or billing mutations. Members with write access can record one local disposition per snapshot and goal through `POST /api/v1/investigation/evidence/feedback` with the same query and snapshot ID. The JSON field `reason` accepts `intentional`, `wrong_target` or `missing_context`. Feedback expires from view on a material change. It does not authorize a repository change.

## Limits and interpretation

The pilot uses existing discovery hints, including the scan's repository-wide sample of up to 35 runs. It cannot certify full discovery. A request reads at most 200 attempts and 20,000 observations. The collector has a 30-second budget, up to 120 API calls, the installation's quota reserve and a source limit of 20 files, 256 KiB per file and 1 MiB total. It refetches incomplete attempts on a subsequent collection. It has no independent sweep or durable mid-page resume.

Legacy records support provisional numeric accounting where there is no published attempt for that workflow window and the grant has never rotated. They lack verified origin and completeness. A false or absent incomplete flag cannot prove completeness. Untrusted attempts have no links or source attribution. Only same-repository pushes and manual dispatches with immutable workflow source can supply a graph. PR head metadata alone leaves revision attribution unresolved. Unsupported matrices, calls, skipped paths, inconsistent times and name collisions can prevent simulation.

The [offline reference](research/lld/replay.py) and Go tests use the checked-in CSV fixtures. The matrix fixture substitutes synthetic leg names for anonymized values. The expected median simulated effects are 30 seconds for reporting, 17.5 seconds for the longest test and zero for the independent benchmark. The retry fixture has 44 earlier intervals totaling 7,185 seconds and two fresh retry intervals totaling 558 seconds.

Run `go test -race -count=1 ./...` with `TEST_DATABASE_URL` pointing to disposable PostgreSQL 16 to include migration, reload and parity cases. Run `go vet ./...`, `npm --prefix web run lint` and `npm --prefix web run build` with Node 22. The tests use simulated GitHub responses and never require a live installation.
