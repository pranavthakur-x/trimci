# TrimCI

TrimCI reviews GitHub Actions workflows, estimates runner costs and investigates evidence from connected repositories. The Next.js interface is in [web](web/README.md); the Go server provides the API, GitHub integration and CLI. A GitHub account and an organization workspace are required for product actions. The service starts empty and does not create sample repositories.

The [workflow evidence guide](docs/evidence-pilot.md) adds read-only investigations for feedback time, runner usage and failures. Collection and the investigation panel are disabled by default and can be enabled independently per workspace.

The [production low-level design](docs/research/lld/production/README.md) covers the full planned product, including public scans, the [AI investigator](docs/research/lld/production/ai.md), approved experiments and measured outcomes. See the [implementation order and release criteria](docs/research/lld/production/release.md) for remaining work.

## Public repository scans

In Overview, an organization owner or admin can start a free, read-only public scan. TrimCI queues it immediately and shows progress, cancellation and recent scans for the active workspace. Public scans never bind an installation. Each workspace can have three active public scans. A PostgreSQL deployment resumes interrupted scans from completed workflows and verified job pages. When GitHub supplies a usable quota reset, the worker can requeue the scan within its lifetime. In-memory development data lasts only for the process lifetime.

The worker uses anonymous GitHub requests. It samples at most 12 workflows and 16 attempts in the last 14 days, with up to eight attempts per workflow. The job view displays up to 50 same-repository jobs per workflow. Coverage is partial, including when API quotas constrain collection. Checks of the current default branch are separate from historical run evidence.

Reports expire after 24 hours. When public verification is older than five minutes, use **Verify public access** to check the repository identity again. Opening a report does not contact GitHub or an AI provider.

**Investigate with AI** runs manually or once on the first workflow when a manager explicitly selects a goal at scan submission. The model can inspect up to 20 numerical job summaries, bounded counts and simulations. A verified decision costs one credit. The protocol is a review proposal. It cannot change the repository. See [implementation status and local verification](docs/production-status.md) for tool limits, billing, history, draft controls, the paired experiment CLI and remaining release work.

For installed repositories, an owner can select one workflow and goal per repository for automatic investigation after eligible completed runs. Each repository has a limit of one automatic investigation per UTC day. See [controlled operations](docs/controlled-operations.md) for setup, experiment execution, billing reconciliation, approval and reversal.

API clients should send `POST /api/v2/scans` with a unique `Idempotency-Key` (16–128 letters, digits, hyphens or underscores) and body `{"source":"public","repo":"fastapi/fastapi"}`. Follow the returned `Location` to poll. The old public-import POST now returns the same 202 receipt and generates a key if omitted.

## Run locally

Use Go 1.26 and Node.js 22 with npm. On the machine running the server, register a GitHub OAuth App at https://github.com/settings/applications/new using `http://localhost:3000` as the homepage and `http://localhost:3000/auth/github/callback` as the authorization callback. Then run this command in an interactive terminal at the repository root:

```sh
make setup-github
```

Use the same port as the browser origin shown as **Local** by Next.js. For example, if the app is running at `http://localhost:3002`, register that homepage and `http://localhost:3002/auth/github/callback`, then run `make setup-github WEB_PORT=3002` to display matching URLs. If `PUBLIC_BASE_URL` is set, it must also match that browser origin. To keep using this port after restarting, run `make dev WEB_PORT=3002` (or `make run-web WEB_PORT=3002` for the web process alone).

Enter the Client ID and Client Secret from that existing app. The secret is hidden while typing. Setup generates a session secret and creates the gitignored `.trimci-app.json` with owner-only permissions; it will not overwrite an existing file. This file contains secrets: keep it private and do not commit or share it. If `make dev` is already running without GitHub credentials, click **Check again** on the sign-in page. Restart `make dev` after rotating credentials on a configured server. To rotate or remove the configuration, securely move or delete the existing file before running setup again; rotating the session secret signs everyone out. If `TRIMCI_APP_CONFIG_PATH` points elsewhere, or GitHub credentials are already set in the environment, the server may use those settings instead.

An OAuth App provides sign-in and verified email for invitations. Repository scanning requires configuring and installing a GitHub App as described below; use that App's client credentials for sign-in when connecting repositories. For local development install the web dependencies and start both services:

```sh
npm ci --prefix web
make dev
```

Open http://localhost:3000. The API listens on port 8080; `PORT` changes it and `TRIMCI_API_URL` tells the web process where to find it. Run `make run-server` and `make run-web` in separate terminals if preferred. The API does not serve the web interface. Without GitHub credentials, the interface can start but sign-in and workspace features are unavailable.

Set `DATABASE_URL` to a PostgreSQL database for durable organizations, invitations, credits, repositories and investigation data. The server runs its migrations on startup. Without it, data is held in memory and disappears at restart. OAuth access tokens are held in server memory even with PostgreSQL: users must sign in again after a restart. Sign-out uses a same-origin `POST /auth/logout` and invalidates the server-side token. `docker compose up postgres` starts a local database; the full compose service runs the API, while the web app runs separately. The compose password is for local development only.

## GitHub setup

Register a GitHub App with user authorization enabled. Set its callback URL to `<PUBLIC_BASE_URL>/auth/github/callback`, its setup URL to `<PUBLIC_BASE_URL>/auth/github/setup`, and its webhook URL to the public API's `/webhooks/github`. `PUBLIC_BASE_URL` is the externally visible web origin, for example `http://localhost:3000` for local sign-in; GitHub must be able to reach the webhook URL independently. Use HTTPS for a deployed service.

Set `GITHUB_CLIENT_ID`, `GITHUB_CLIENT_SECRET`, a strong `SESSION_SECRET`, `PUBLIC_BASE_URL`, `GITHUB_APP_ID`, `GITHUB_APP_SLUG`, `GITHUB_WEBHOOK_SECRET`, and either `GITHUB_APP_PRIVATE_KEY_PATH` or `GITHUB_APP_PRIVATE_KEY_PEM`. Grant the App user permission to read email addresses, and repository permissions to read metadata, contents, Actions and pull requests. Subscribe to workflow run, pull request, installation and installation repository events. Optional GitHub-writing features need the corresponding write permissions and an explicit repository configuration; start with read-only permissions for auditing. Classic OAuth sign-in requests `user:email`; scanning requires a GitHub App installation. Install the App for the repositories to be selected. Repository selection is checked against the signed-in user's current GitHub access; a repository may belong to only one TrimCI workspace.

If you already signed in with a GitHub App client through `make setup-github`, add the same App's signing credentials on the server machine:

```sh
make setup-github-app
```

Enter the App ID, App slug, and **path** to the downloaded unencrypted RSA `.pem` private key when prompted; do not paste the key contents. Alternatively set `GITHUB_APP_ID`, `GITHUB_APP_SLUG`, and `GITHUB_APP_PRIVATE_KEY_PATH` in the command environment. Quoted paths and Windows download paths under WSL are supported. The command stores the key alongside the existing sign-in credentials in the gitignored, owner-only `.trimci-app.json`, preserving other fields. It refuses to replace different App credentials. Keep this file private: it contains both the client secret and the private key. Offline setup checks the key format but cannot verify that the App ID, key and client credentials belong together.

Install the same GitHub App on the repositories to be scanned, then click **Check again** in the repository selector. Updated servers can load the first signing configuration without restarting; an older API must be restarted. **Without `DATABASE_URL`, restarting clears the in-memory workspaces, credits and repository data**; with or without PostgreSQL, users must sign in again. Setup does not grant GitHub access or credits.

After signing in, create an organization or accept an invitation sent to a verified GitHub email address. The creator is its owner. Owners can manage admins, members and viewers; admins can manage members and viewers. Members can perform processing, and viewers can inspect data. Owners and admins control repository selection and billing. The active workspace is rechecked for every request.

## Credits and invitations

New workspaces start with `TRIMCI_INITIAL_CREDITS` credits (default `0`). Processing requires credits: workflow review, workflow comparison, finding explanation or chat and each initial installed repository scan cost one credit. An eligible opened or synchronized pull request guardrail check that produces an advisory also costs one credit; ignored, unchanged, invalid and failed checks do not. Passive viewing and observation are free. Failed scans are refunded; a completed paid review can collect benchmark evidence. A workspace without enough credits cannot start paid processing.

Configure `STRIPE_SECRET_KEY`, `STRIPE_PRICE_CREDITS` (a one-time price), `STRIPE_WEBHOOK_SECRET`, and optionally `TRIMCI_CREDIT_PACK_SIZE` (positive integer, default `100`). Send Stripe events to `/webhooks/stripe`, including `checkout.session.completed` and `checkout.session.async_payment_succeeded`. Paid checkout sessions grant the configured pack once; signature and checkout metadata are verified. Test the complete flow with Stripe test credentials before deployment.

Email is optional. Configure `TRIMCI_SMTP_HOST`, `TRIMCI_SMTP_PORT` (default `587`), `TRIMCI_SMTP_FROM`, and, if needed, `TRIMCI_SMTP_USER` and `TRIMCI_SMTP_PASSWORD`. SMTP must support STARTTLS. If sending is unavailable, an admin can copy the invitation link and share it securely. Invitations expire after 72 hours, are single-use, and require a fresh matching verified GitHub email. Resending rotates the token and invalidates the prior link; admins can also revoke it.

## Review and investigation

The [implementation plan](docs/implementation-plan.md) compares CI optimization tools and lays out a proposed pilot for PR cost checks, measured outcomes and shared workflow rollouts.

Repository views, pasted YAML reviews and CLI audits report static workflow checks separately from proposed patches. On Overview, **Across repositories** groups shared action and workflow references, repeated warnings and open patches within the active workspace. See the [review and rule guide](docs/product-review.md) for sources, limits and suggested verification steps. The [prompt directory](prompts/README.md) contains the assistant instructions embedded during the Go build.

Review and comparison work from supplied YAML and scenario assumptions. Estimates use runner pricing and may omit reusable workflows, unknown runner rates, allowances or discounts. They do not execute workflows. Check compatibility, required checks and security before applying a patch.

Repository investigations use recorded workflows and job observations to explain findings and estimate opportunities. Feedback and validation record the user's decisions and evidence; they do not prove that a change caused savings. Measurements need comparable runs and can be affected by unrelated changes. Import a GitHub Actions usage JSON document containing `usageItems` with date, product, repository, unit, quantity, unit price and gross, discount and net amounts. Only matching repository days with recorded jobs contribute to the comparison. No billing figure is invented for missing days; reconcile estimates against actual billing.

Investigations inspect at most 40 workflows, 64 jobs per workflow and 90 days of recorded runs. Requests are limited to 2,000 bytes, and processing is limited per organization on each server process. The model receives bounded summaries and can suggest only structured timeout or artifact-retention edits; advisory notes carry no patch. Generated diffs omit unchanged YAML context and contain only validated numeric timeout or retention changes. Review the diff against the current workflow before applying it: a zero-context patch may require `git apply --unidiff-zero` and will fail if the file has changed. Accepting a note records a preference and does not push changes to GitHub.

Set `OPENAI_API_KEY` to enable optional AI assistance; `OPENAI_MODEL` and `OPENAI_BASE_URL` override its defaults. The model receives selected workflow and finding context. Secret detection and redaction are best effort, so keep credentials out of workflows and prompts. Deterministic analysis remains available when AI is disabled or unavailable.

GitHub writes are disabled by default (`audit-only`). Enabling an appropriate mode in `.trimci.yml` and granting the App write permissions are explicit opt-ins; review generated changes and repository rules before enabling them.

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

The CLI corpus is test input, not a hosted workspace. `GITHUB_TOKEN` is optional for public CLI audits. To exercise PostgreSQL integration tests, set `TEST_DATABASE_URL` to a disposable database. Browser review uses `POST /api/v1/analyze-yaml` and comparison uses `POST /api/v1/firewall/evaluate`.
