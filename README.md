# TrimCI

TrimCI reviews GitHub Actions workflows, proposes YAML edits and estimates runner costs. The product UI is a Next.js app in [web](web/README.md). A Go API powers the reviews, GitHub App and CLI.

[![Workflow review with a checked diff and the estimated monthly runner cost](docs/screenshots/workflow-review.webp)](docs/screenshots/workflow-review.webp)

[Homepage](docs/screenshots/homepage.webp) · [Sample workspace](docs/screenshots/workspace.webp) · [Workflow review](docs/screenshots/workflow-review.webp)

## Run locally

Use Go 1.26 and Node.js 22 with npm. From the repository root, run

```sh
npm ci --prefix web
make dev
```

Open [TrimCI](http://localhost:3000/), [review a workflow](http://localhost:3000/audit), [compare workflows](http://localhost:3000/compare) or [browse the workspace](http://localhost:3000/app). The API defaults to port 8080 and also serves a minimal standalone interface.

Local mode uses in-memory storage and includes two sample repositories. Sample pull requests and measurements are simulated. Set `TRIMCI_EMPTY_START=true` to start empty, or configure `DATABASE_URL` for PostgreSQL. Without OAuth, anyone who can reach the service has access to the shared workspace. Keep this mode on a trusted development machine.

For a different API port set `PORT` on the Go process and `TRIMCI_API_URL` on the web process. To run the API and UI separately, use `make run-server` and `make run-web` in separate terminals.

## Try a review

1. Open the homepage example at 500 runs per month and four billed minutes per job. Its single private macOS job costs an estimated $124 per month at $0.062 per minute. Linux at $0.006 per minute costs $12 under the same assumptions.
2. Select **Run this example**. Inspect the diff, apply it to the editor, and check the new cost. Undo or download the YAML. No GitHub repository is changed.
3. Try **Public** to see how free standard hosted runners change the result. Unknown runners, reusable workflows and complex matrices are marked as unpriced. A partial comparison has no total delta.

Static review checks workflow structure, lint regressions, selected security risks and patch hygiene. It does not execute jobs. Review required checks, OS compatibility, deployment gates, lockfiles and artifact requirements before using a patch.

Pricing uses [GitHub runner list prices](https://docs.github.com/en/billing/reference/actions-runner-pricing). The model assumes every job runs at the specified duration and frequency. It excludes plan allowances, discounts, storage and trigger frequency changes. Changing runners can change runtime. Some repository recommendations simulate a reduction in runtime against sampled jobs. Estimates can overlap.

For tracked merges, TrimCI compares median cost per successful non-fork run of the same workflow in the 14 days before and after the merge. It projects the difference using the observed post-merge run count. Both windows need job data. This is a sampled estimate, and unrelated changes to that workflow can affect it. Reconcile results against actual billing before quoting a return on investment.

## Optional AI review

Set `OPENAI_API_KEY` on the API server and restart it. `OPENAI_MODEL` and `OPENAI_BASE_URL` override the default model and OpenAI-compatible base URL. The provider must support Chat Completions, tool calls, and JSON responses. Enable **AI review** when running a review. Opening an example, applying a patch and undoing edits use local checks only.

The reviewer receives job identifiers, dependencies, runner and matrix metadata. It can select up to six jobs to inspect. The second request includes action names, recognized command verbs, and configuration flags for those jobs. The model can return up to three advisory notes. The server checks references to jobs and steps and determines source lines. It controls pricing and patches. The model cannot run commands or write to GitHub. Review is skipped on recognized credentials and local findings remain available if the model fails.

The separate finding chat sends a redacted diff, rationale and question to the configured provider. Redaction is best effort. Keep secrets out of workflows and prompts.

## GitHub App

Use `GITHUB_APP_ID`, `GITHUB_APP_PRIVATE_KEY_PATH` or `GITHUB_APP_PRIVATE_KEY_PEM`, and `GITHUB_WEBHOOK_SECRET`. Deliver GitHub webhooks to `/webhooks/github` on the API. Sign-in uses `GITHUB_CLIENT_ID`, `GITHUB_CLIENT_SECRET`, `SESSION_SECRET` and an HTTPS `PUBLIC_BASE_URL`. The hosted workspace currently supports personal owners and active organization owners. It does not delegate access to individual repo collaborators.

The default repository mode is `audit-only`. To allow PR comments and optional AI review of changed workflows without automatically creating draft PRs, opt in on the default branch in `.trimci.yml`.

```yaml
version: 1
mode: draft-pr
maxOpenPrs: 0
enablePrCostGuardrail: true
enableAIReview: true
enableCacheAutoCleaner: false
```

Writable mode also allows the GitHub issue integration. The guardrail posts advisory comments on opened or updated pull requests. It uses a 150-run, four-minute scenario and checks up to three changed workflow files with AI. The initial repository scan requests up to 35 recent completed runs across the repository. Run coverage depends on GitHub permissions and API limits. Completed-run events refresh job records, and installed repositories are rescanned periodically.

## CLI and checks

```sh
make build
./bin/trimci audit-dir ./testdata/corpus/bloated-monorepo
./bin/trimci audit-github owner/repository
make vet
make test
npm run lint --prefix web
npm run build --prefix web
```

`GITHUB_TOKEN` is optional for public CLI audits. The browser review endpoint is `POST /api/v1/analyze-yaml`. The comparison endpoint is `POST /api/v1/firewall/evaluate`.

Before selling a hosted plan, validate installation and permission revocation for each tenant, test the billing lifecycle in Stripe test mode, set provider budgets, and run a full measurement window against real billing data. The price tiers in the UI are product assumptions.
