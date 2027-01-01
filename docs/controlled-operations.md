# Controlled operations

## Investigate an installed workflow

Use PostgreSQL for durable state. Configure a GitHub App installation and webhook delivery, a funded workspace, and a server-side model key. Set both `TRIMCI_EVIDENCE_WORKSPACES` and `TRIMCI_EVIDENCE_COLLECT_WORKSPACES` to include the workspace ID. Restart the API after changing those variables. Open the repository investigation, choose a workflow and goal, and enable automatic investigation as an owner.

One selection is active per repository. Replacement invalidates queued jobs for the previous selection. A completed same-repository run must have a complete attempt in the 14-day evidence window. The worker rechecks policy and evidence during investigation. The limit is one automatic case per UTC day per repository, including uncertain attempts. A completed validated decision costs one credit. A changed snapshot can invalidate the displayed decision. A new installation or grant requires fresh consent.

Public scans are separate. They sample GitHub anonymously. A scan has up to three worker claims and expires after 24 hours. Quota delays apply when a reset time is known. A resumed page must belong to the same completed attempt. Missing call metadata, inaccessible dependencies and unavailable historical files remain unknown.

For installed history, a follow-up queue job enumerates completed runs in the frozen 14-day window. A queue checkpoint preserves the next page, time intervals and pending run IDs. Quota deferrals retain the job ID. A new grant or installation invalidates the work. Read the workflow graph as current source references and the revision list as historical observations. Neither supplies historical ownership.

## Evaluate the investigator

Run offline validation first. The example is synthetic and must be excluded from release scoring.

```sh
go run ./cmd/trimci eval-investigator testdata/investigator-example.json
go run ./cmd/trimci eval-investigator holdouts.json --max-cases 100
```

Supply a JSON array of cases with a goal, a reviewed expected probe and one to twenty numeric jobs. Each job represents a distinct run. A shared positive cohort number denotes matching workloads, revisions and runner class. Leave it zero for unconfirmed matches. Each step is an ordered duration in seconds. Duplicate provider inputs and unsupported labels fail before any request.

For an operator-approved paid run, configure OPENAI_API_KEY and OPENAI_MODEL, verify the provider endpoint, then use the digest from the offline run.

```sh
go run ./cmd/trimci eval-investigator holdouts.json --max-cases 100 --live --repeats 3 --approve "$DATASET_SHA256"
```

Budget for up to nine provider turns per case for three passes. A single diagnostic pass is the default. The provider receives numerical observations and server-owned choices. The expected label is withheld. The report retains each validated decision, majority probe matches, unstable cases, unresolved decisions, attempted turns and elapsed time. The baseline selects failure for failure investigations and context otherwise. Unresolved cases cause a nonzero exit. The score does not cover abstention quality, harmful changes, actual savings or all release gates.

## Run and reconcile an experiment

Use the probe ID from the investigation to choose a server-defined protocol. Open **Prepare a paired experiment** to download a schedule, or adapt the example schedule to independent workloads and preregister the endpoint, margin, tolerated loss, spend and timeout. Use a trusted harness in an isolated environment with an externally enforced budget. The CLI runs a local program with your OS permissions. A fresh directory and minimal environment do not provide a sandbox.

```sh
go run ./cmd/trimci run-trial testdata/reviewed-schedule.json /absolute/path/to/harness
go run ./cmd/trimci run-trial testdata/reviewed-schedule.json /absolute/path/to/harness --approve "$REVIEWED_DIGEST" > record.json
jq '.trial' record.json > trial.json
go run ./cmd/trimci measure trial.json
go run ./cmd/trimci reconcile testdata/paired-trial.json testdata/paired-charges.json
```

Review both files before approving. The digest binds the schedule bytes and executable bytes. Pin external dependencies separately. Each invocation receives three arguments in order, the probe, workload ID and arm (baseline or candidate). It must emit one JSON object on standard output within 16 KiB. Provide a lower-is-better numeric endpoint, integer spend_cents, SHA-256 hex values for context_digest, tests_digest and outputs_digest, negative_control_failed set to true after the negative control fails as expected, and secondary set to passed only after all secondary constraints pass. The harness must compute these observations independently. Preserve stopped records.

For real reconciliation replace both example inputs. Use an isolated USD invoice scope with unique source line IDs, nonnegative integer cents, and a baseline and candidate charge for every measured block. Account for model and extra_ci overhead. Never count the same charge twice. The example nets four synthetic cents. A matching sum verifies arithmetic on the supplied scope. It cannot establish invoice authenticity, attribution or future realized savings.

## Deliver and reverse a change

Use audit-only for read-only reviews. A review expires after ten minutes. With draft-pr, an owner opens a finding and reviews the exact diff, then approves a draft. Auto-pr permits unattended eligible drafts. A stale base, policy change, unmatched reservation, cap or workflow cost regression can block delivery. An ambiguous create is checked against GitHub immediately. The restart worker checks due receipts after two minutes and rechecks unresolved cases at thirty-minute intervals without resending a create. A branch created before the signed commit was recorded is never adopted from its name. If unresolved, preserve the reservation and inspect the remote branch, parent, signed commit and PR before intervening.

On Savings, a per-run cost increase can offer a reversal for a merged TrimCI PR. The server checks the original single-file intervention, signed commit and current file before presenting the inverse diff. A changed file requires manual review. Approval creates a draft and leaves merge decisions to maintainers. Reversals skip benchmark promotion. A reversal does not automatically clear a freeze. The monitor uses the configured observation window and recorded successful runs, so this signal can miss a transient failure or a change in workload mix.

## Compare imported bills

On Savings, an owner or admin can replace the previous comparison with an Actions usage JSON export up to 4 MiB. Include all repository rows for the dates of interest. The importer checks quantity, price, gross, discount and net and rejects duplicate matching lines. The comparison omits the merge day, current UTC day and any day lacking matched, fully priced jobs. Reimport after the window closes. A complete comparison is a repository spending observation. Changes in other workflows or volume can affect the result.

## Exercise disaster recovery

Run `uv run scripts/verify-recovery.py` to create two disposable local clusters, apply the schema, seed a history cursor, back up, restore and check the job fields. The drill appends bytes to the disposable archive and verifies that checksum validation blocks another restore. It never restores to the configured application database.
