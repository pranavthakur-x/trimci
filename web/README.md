# TrimCI web

The [root guide](../README.md) covers GitHub App setup, organization access, credits, email, PostgreSQL and the API. Run `npm ci` and `npm run dev` in this directory with the Go API running. `TRIMCI_API_URL` defaults to `http://127.0.0.1:8080`. The interface starts without GitHub configuration, but sign-in and processing require a configured GitHub App and workspace.

## Checks

Run `npm run lint` and `npm run build`. With a signed-in account and credits, review a workflow, compare two workflows, connect a repository, and inspect its investigation and feedback. Confirm invalid input does not spend credits, workspace switches isolate data, invitation links expire or rotate, and disabled integrations report their state. Actual GitHub billing imports require matching recorded job dates; estimates are not a substitute for invoices.

The original homepage artwork is [alpine.webp](public/alpine.webp); branding, typography and controls are rendered by the app.
