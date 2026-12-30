"use client";

import { FormEvent, useEffect, useMemo, useState } from "react";
import { CreditCard, MessageCircle, RotateCcw, Sparkles, UserRound } from "lucide-react";
import { useWorkspace } from "@/components/WorkspaceProvider";
import { api } from "@/lib/api";
import { splitRepo } from "@/lib/format";
import type { Dashboard } from "@/lib/types";

export default function SettingsPage() {
  const { session, dashboard, setDashboard, refresh } = useWorkspace();
  const [error, setError] = useState("");
  const [note, setNote] = useState("");
  const orgs = useMemo(() => {
    const fromSession = (session.orgs || []).filter(Boolean);
    if (fromSession.length) return fromSession;
    const owners: string[] = [];
    for (const rv of dashboard?.repositories || []) {
      const owner = splitRepo(rv.repository.full_name).owner;
      if (owner && !owners.includes(owner)) owners.push(owner);
    }
    if (!owners.length && session.login) owners.push(session.login);
    return owners;
  }, [session, dashboard]);
  const defaultOrg = orgs[0] || session.login || "";
  const [org, setOrg] = useState(defaultOrg);

  useEffect(() => {
    if (defaultOrg) setOrg(defaultOrg);
  }, [defaultOrg]);

  async function checkout(plan: "pro" | "team", login: string) {
    setError("");
    setNote("");
    try {
      const data = await api<{ url?: string }>("/api/v1/billing/checkout", {
        method: "POST",
        body: JSON.stringify({ plan, login }),
      });
      if (data.url) window.location.href = data.url;
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not start checkout");
    }
  }

  async function saveSlack(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setError("");
    setNote("");
    const form = new FormData(e.currentTarget);
    try {
      await api("/api/v1/settings/slack", {
        method: "POST",
        body: JSON.stringify({
          login: String(form.get("org") || org),
          webhook_url: String(form.get("url") || ""),
        }),
      });
      setNote("Slack webhook saved.");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not save the Slack webhook");
    }
  }

  async function resetSample() {
    setError("");
    try {
      const dash = await api<Dashboard>("/api/v1/demo/seed", { method: "POST" });
      setDashboard(dash);
      setNote("Sample data reset.");
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not reset sample data");
    }
  }

  return (
    <>
      <header className="page-bar">
        <h1>Settings</h1>
        <p className="summary">Account, billing, and Slack reports for this workspace.</p>
      </header>
      <div className="page-body settings-stack">
        <div className="card settings-card">
          <h2>
            <UserRound size={16} aria-hidden="true" />
            Account
          </h2>
          {session.oauth_required ? (
            session.signed_in ? (
              <>
                <p>
                  Signed in as {session.login}. You can manage your own repositories and organizations where
                  you are an owner.
                </p>
                <p style={{ marginTop: 12 }}>
                  {/* eslint-disable-next-line @next/next/no-html-link-for-pages */}
                  <a className="btn" href="/auth/logout">
                    Sign out
                  </a>
                </p>
              </>
            ) : (
              <>
                <p>Sign in to manage this workspace.</p>
                <p style={{ marginTop: 12 }}>
                  {/* eslint-disable-next-line @next/next/no-html-link-for-pages */}
                  <a className="btn btn-primary" href="/auth/github">
                    Sign in with GitHub
                  </a>
                </p>
              </>
            )
          ) : (
            <p>This local workspace does not require sign-in.</p>
          )}
        </div>
        <div className="card settings-card" id="ai">
          <h2>
            <Sparkles size={16} />
            AI review <span className="chip">{session.ai_configured ? "Configured" : "Off"}</span>
          </h2>
          <p>
            {session.ai_configured
              ? "Enable AI review when you run a workflow check. It inspects selected jobs and suggests what to verify."
              : "Set OPENAI_API_KEY on the API server and restart it to enable optional AI review. OPENAI_MODEL and OPENAI_BASE_URL can select a compatible provider."}
          </p>
          <p>
            The reviewer sends job structure, action names and recognized commands. It cannot execute steps or
            edit a repository. The separate finding chat sends your question and a redacted diff to the same
            provider.
          </p>
          <p>
            To opt into PR reviews on a writable GitHub App installation, set{" "}
            <code>enableAIReview: true</code> and <code>enablePrCostGuardrail: true</code> in{" "}
            <code>.trimci.yml</code>.
          </p>
        </div>
        <div className="card settings-card" id="billing">
          <h2>
            <CreditCard size={16} aria-hidden="true" />
            Plan
          </h2>
          <p>
            Pro covers up to 15 private repositories for $99 per month. Team covers unlimited private
            repositories for $299 per month.
          </p>
          {session.billing_configured ? (
            <form
              className="settings-form"
              onSubmit={(e) => {
                e.preventDefault();
                void checkout("pro", org);
              }}
            >
              <label htmlFor="billing-org">Organization</label>
              <select
                id="billing-org"
                className="input"
                value={org}
                name="org"
                onChange={(e) => setOrg(e.target.value)}
              >
                {(orgs.length ? orgs : [org || "Workspace"]).map((item) => (
                  <option key={item} value={item}>
                    {item}
                  </option>
                ))}
              </select>
              <div className="actions-row">
                <button type="submit" className="btn btn-primary">
                  Upgrade to Pro
                </button>
                <button type="button" className="btn" onClick={() => void checkout("team", org)}>
                  Upgrade to Team
                </button>
              </div>
            </form>
          ) : (
            <p className="muted">Billing is not configured on this server.</p>
          )}
        </div>
        <div className="card settings-card">
          <h2>
            <MessageCircle size={16} aria-hidden="true" />
            Slack reports
          </h2>
          <p>Send a savings update to Slack when a measurement window closes.</p>
          <form className="settings-form" onSubmit={(e) => void saveSlack(e)}>
            <label htmlFor="slack-org">Organization</label>
            <select
              id="slack-org"
              className="input"
              name="org"
              value={org}
              onChange={(e) => setOrg(e.target.value)}
            >
              {(orgs.length ? orgs : [org || "Workspace"]).map((item) => (
                <option key={item} value={item}>
                  {item}
                </option>
              ))}
            </select>
            <label htmlFor="slack-url">Slack webhook URL</label>
            <input
              id="slack-url"
              className="input"
              name="url"
              type="url"
              placeholder="https://hooks.slack.com/services/..."
              autoComplete="off"
            />
            <button type="submit" className="btn btn-primary">
              Save Slack webhook
            </button>
          </form>
        </div>
        {!session.oauth_required ? (
          <div className="card settings-card">
            <h2>
              <RotateCcw size={16} aria-hidden="true" />
              Sample data
            </h2>
            <p>Reset the local sample repositories used for exploring this workspace.</p>
            <p style={{ marginTop: 12 }}>
              <button type="button" className="btn" onClick={() => void resetSample()}>
                Reset sample data
              </button>
            </p>
          </div>
        ) : null}
        {error ? (
          <p className="add-error" role="alert">
            {error}
          </p>
        ) : null}
        {note ? <p className="muted">{note}</p> : null}
      </div>
    </>
  );
}
