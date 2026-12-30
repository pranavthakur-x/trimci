"use client";

import Link from "next/link";
import { FormEvent, useMemo, useState } from "react";
import { useRouter } from "next/navigation";
import { CircleDollarSign, FolderGit2, ListTodo, Plus } from "lucide-react";
import { motion } from "motion/react";
import { AnimatedMeter, FadeUp, NumberTicker, SpendSavingsChart } from "@/components/MotionPrimitives";
import { useWorkspace } from "@/components/WorkspaceProvider";
import { api } from "@/lib/api";
import {
  confirmedSavings,
  displayTitle,
  money,
  openIssueCount,
  possibleSavings,
  repoHref,
  repoInitial,
  splitRepo,
  workflowFile,
} from "@/lib/format";
import type { Dashboard } from "@/lib/types";

export default function OverviewPage() {
  const router = useRouter();
  const { session, dashboard, loading, error, refresh, setDashboard } = useWorkspace();
  const [slug, setSlug] = useState("");
  const [addError, setAddError] = useState("");
  const [adding, setAdding] = useState(false);

  const repos = useMemo(() => {
    return [...(dashboard?.repositories || [])].sort((a, b) => {
      if (!dashboard) return 0;
      return possibleSavings(dashboard, b.repository.id) - possibleSavings(dashboard, a.repository.id);
    });
  }, [dashboard]);

  const totals = useMemo(() => {
    if (!dashboard) return { open: 0, possible: 0, confirmed: 0 };
    return repos.reduce(
      (acc, rv) => {
        acc.open += openIssueCount(dashboard, rv.repository.id);
        acc.possible += possibleSavings(dashboard, rv.repository.id);
        acc.confirmed += confirmedSavings(dashboard, rv.repository.id);
        return acc;
      },
      { open: 0, possible: 0, confirmed: 0 },
    );
  }, [dashboard, repos]);

  const openIssues = useMemo(() => {
    if (!dashboard) return [];
    const repoById = new Map(dashboard.repositories.map((rv) => [rv.repository.id, rv]));
    return (dashboard.findings || [])
      .filter((f) => f.status === "open")
      .sort((a, b) => Number(b.est_monthly_savings_usd || 0) - Number(a.est_monthly_savings_usd || 0))
      .map((f) => ({ finding: f, repo: repoById.get(f.repo_id) }));
  }, [dashboard]);

  async function addRepository(e: FormEvent) {
    e.preventDefault();
    setAddError("");
    if (!slug.trim()) {
      setAddError("Enter a repository as owner/repo.");
      return;
    }
    setAdding(true);
    try {
      const dash = await api<Dashboard>("/api/v1/audit-github", {
        method: "POST",
        body: JSON.stringify({ repo: slug.trim() }),
      });
      setDashboard(dash);
      const added = (dash.repositories || []).find((rv) => rv.repository.full_name.toLowerCase() === slug.trim().toLowerCase());
      if (added) router.push(repoHref(added.repository.full_name));
    } catch (err) {
      setAddError(err instanceof Error ? err.message : "Could not add that repository");
    } finally {
      setAdding(false);
    }
  }

  if (session.oauth_required && !session.signed_in) {
    return (
      <>
        <header className="page-bar"><h1>Sign in</h1></header>
        <div className="page-body">
          <div className="card empty-state">
            <h2>Sign in with GitHub</h2>
            <p>Sign in to see the repositories for your account and organizations.</p>
            {/* eslint-disable-next-line @next/next/no-html-link-for-pages */}
            <p style={{ marginTop: 12 }}><a className="btn btn-primary" href="/auth/github">Sign in with GitHub</a></p>
          </div>
        </div>
      </>
    );
  }

  return (
    <>
      <header className="page-bar">
        <div className="page-bar-row">
          <div>
            <div className="kicker">Workspace</div>
            <h1>Overview</h1>
            <p className="summary">Open issues, possible savings, and cache pressure across this workspace.</p>
          </div>
          <form className="add-form" onSubmit={(e) => void addRepository(e)}>
            <label className="sr-only" htmlFor="add-repo-input">Repository</label>
            <input id="add-repo-input" className="input" value={slug} onChange={(e) => setSlug(e.target.value)} placeholder="owner/repo" autoComplete="off" />
            <button className="btn btn-primary" type="submit" disabled={adding}>
              <Plus size={15} aria-hidden="true" />
              {adding ? "Adding…" : "Add repository"}
            </button>
          </form>
        </div>
        {addError ? <p className="add-error" role="alert">{addError}</p> : null}
      </header>
      <div className="page-body">
        {loading ? <p className="muted">Loading…</p> : null}
        {error ? (
          <div className="card empty-state">
            <h2>Could not load repositories</h2>
            <p>The workspace list did not load. Try again.</p>
            <p style={{ marginTop: 12 }}><button className="btn btn-primary" type="button" onClick={() => void refresh()}>Retry</button></p>
          </div>
        ) : null}
        {!loading && !error && !repos.length ? (
          <div className="card empty-state">
            <h2>Add your first repository</h2>
            <p>Enter a GitHub repository as owner/repo. TrimCI reads its workflows and lists changes that lower the cost.</p>
          </div>
        ) : null}
        {!loading && !error && dashboard && repos.length ? (
          <>
            <div className="spend-hero">
              <FadeUp className="card spend-card primary" delay={0}>
                <div className="metric-top">
                  <div className="metric-label">Possible savings</div>
                  <span className="metric-icon"><CircleDollarSign size={15} aria-hidden="true" /></span>
                </div>
                <div className="metric-value">
                  <NumberTicker value={totals.possible} prefix="$" decimals={2} />
                </div>
                <div className="metric-note">Per month, if the open changes are applied</div>
              </FadeUp>
              <FadeUp className="card spend-card" delay={0.05}>
                <div className="metric-top">
                  <div className="metric-label">Confirmed savings</div>
                  <span className="metric-icon"><CircleDollarSign size={15} aria-hidden="true" /></span>
                </div>
                <div className="metric-value">
                  <NumberTicker value={totals.confirmed} prefix="$" decimals={2} />
                </div>
                <div className="metric-note">Measured 14 days post-merge</div>
              </FadeUp>
              <FadeUp className="card spend-card" delay={0.1}>
                <div className="metric-top">
                  <div className="metric-label">Open issues</div>
                  <span className="metric-icon"><ListTodo size={15} aria-hidden="true" /></span>
                </div>
                <div className="metric-value">
                  <NumberTicker value={totals.open} />
                </div>
                <div className="metric-note">{repos.length} {repos.length === 1 ? "repository" : "repositories"} in this workspace</div>
              </FadeUp>
            </div>

            <FadeUp delay={0.12}>
              <SpendSavingsChart confirmedMonthly={totals.confirmed} possibleMonthly={totals.possible} />
            </FadeUp>

            <div className="workspace-grid">
              <section className="card issue-list">
                <div className="section-head">
                  <h2><ListTodo size={15} aria-hidden="true" />Open issues</h2>
                  <span>{openIssues.length} waiting</span>
                </div>
                {openIssues.length ? openIssues.map(({ finding, repo }, idx) => {
                  if (!repo) return null;
                  const { name } = splitRepo(repo.repository.full_name);
                  return (
                    <motion.div
                      key={finding.id}
                      initial={{ opacity: 0.9, y: 4 }}
                      animate={{ opacity: 1, y: 0 }}
                      transition={{ duration: 0.2, delay: Math.min(idx * 0.02, 0.12) }}
                    >
                      <Link className="issue-row" href={repoHref(repo.repository.full_name, `/issues/${encodeURIComponent(finding.id)}`)}>
                        <span className="status-dot status-open" aria-hidden="true" />
                        <div>
                          <div className="issue-title">{displayTitle(finding)}</div>
                          <div className="issue-file">{name} · {workflowFile(finding.workflow_path)}{repo.is_sample ? " · Sample" : ""}</div>
                        </div>
                        <div className={`issue-save${Number(finding.est_monthly_savings_usd || 0) === 0 ? " is-zero" : ""}`}>
                          {money(finding.est_monthly_savings_usd)}
                        </div>
                      </Link>
                    </motion.div>
                  );
                }) : (
                  <div className="empty-inline">No open issues in this workspace.</div>
                )}
              </section>
              <aside className="card repo-stack">
                <div className="section-head">
                  <h2><FolderGit2 size={15} aria-hidden="true" />Repositories</h2>
                  <span>{repos.length}</span>
                </div>
                {repos.map((rv) => {
                  const { owner, name } = splitRepo(rv.repository.full_name);
                  const cache = Number(rv.cache_active_gb || 0).toFixed(1);
                  const pct = Math.max(0, Math.min(100, Number(rv.cache_usage_pct || 0)));
                  return (
                    <Link key={rv.repository.id} className="repo-tile" href={repoHref(rv.repository.full_name)}>
                      <div className="repo-id">
                        <span className="repo-avatar" aria-hidden="true">{repoInitial(name)}</span>
                        <div>
                          <div className="repo-name-row">
                            <span className="repo-name">{name}</span>
                            {rv.is_sample ? <span className="chip">Sample</span> : null}
                          </div>
                          <div className="repo-owner">{owner} · {openIssueCount(dashboard, rv.repository.id)} open</div>
                        </div>
                      </div>
                      <div className="repo-side">
                        <div className="repo-save">{money(possibleSavings(dashboard, rv.repository.id))}</div>
                        <div className="cache-label">{cache} / 10 GB</div>
                        <AnimatedMeter pct={pct} warn={rv.near_ten_gb_cliff} />
                      </div>
                    </Link>
                  );
                })}
              </aside>
            </div>
          </>
        ) : null}
      </div>
    </>
  );
}
