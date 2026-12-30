"use client";

import Link from "next/link";
import { FormEvent, Suspense, useEffect, useRef, useState } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import {
  ArrowRight,
  ArrowUpRight,
  ChevronRight,
  CircleCheck,
  Clock3,
  FileSearch,
  FolderGit2,
  GitPullRequest,
  Plus,
  TrendingDown,
  X,
} from "lucide-react";
import { GitHubMark } from "@/components/Brand";
import { UsageChart } from "@/components/UsageChart";
import { useWorkspace } from "@/components/WorkspaceProvider";
import { api } from "@/lib/api";
import {
  confirmedSavings,
  displayTitle,
  money,
  openIssueCount,
  possibleSavings,
  repoHref,
  splitRepo,
  workflowFile,
} from "@/lib/format";
import type { Dashboard } from "@/lib/types";

export default function OverviewPage() {
  return (
    <Suspense>
      <Overview />
    </Suspense>
  );
}

function Overview() {
  const router = useRouter();
  const params = useSearchParams();
  const { session, dashboard, loading, error, refresh, setDashboard } = useWorkspace();
  const [slug, setSlug] = useState("");
  const [addError, setAddError] = useState("");
  const [adding, setAdding] = useState(false);
  const [group, setGroup] = useState("open");
  const [samples, setSamples] = useState(false);
  const dialog = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    if (!loading && params.get("add") === "1" && !dialog.current?.open) dialog.current?.showModal();
  }, [params, loading]);

  async function addRepository(e: FormEvent) {
    e.preventDefault();
    const repo = slug
      .trim()
      .replace(/^https?:\/\/github\.com\//i, "")
      .replace(/\/+$/, "")
      .replace(/\.git$/i, "");
    if (!/^[\w.-]+\/[\w.-]+$/.test(repo)) {
      setAddError("Enter owner/repo or a GitHub repository URL.");
      return;
    }
    setAdding(true);
    setAddError("");
    try {
      const dash = await api<Dashboard>("/api/v1/audit-github", {
        method: "POST",
        body: JSON.stringify({ repo }),
      });
      setDashboard(dash);
      const added = dash.repositories.find(
        (rv) => rv.repository.full_name.toLowerCase() === repo.toLowerCase(),
      );
      if (added) router.push(repoHref(added.repository.full_name));
      else {
        setSamples(false);
        dialog.current?.close();
      }
    } catch (err) {
      setAddError(err instanceof Error ? err.message : "The scan failed. Try again.");
    } finally {
      setAdding(false);
    }
  }

  if (session.oauth_required && !session.signed_in)
    return (
      <div className="page-body">
        <div className="card empty-state">
          <h2>Your workspace</h2>
          <p>Sign in to review repositories from your GitHub account and organizations.</p>
          <Link className="btn btn-primary" prefetch={false} href="/auth/github">
            <GitHubMark size={16} /> Sign in with GitHub
          </Link>
        </div>
      </div>
    );

  const all = dashboard?.repositories || [];
  const hasLive = all.some((rv) => !rv.is_sample);
  const hasSamples = all.some((rv) => rv.is_sample);
  const sampleMode = hasSamples && (!hasLive || samples);
  const repos = all
    .filter((rv) => rv.is_sample === sampleMode)
    .sort(
      (a, b) => possibleSavings(dashboard!, b.repository.id) - possibleSavings(dashboard!, a.repository.id),
    );
  const repoMap = new Map(repos.map((rv) => [rv.repository.id, rv]));
  const findings = (dashboard?.findings || [])
    .filter((f) => repoMap.has(f.repo_id))
    .sort((a, b) => b.est_monthly_savings_usd - a.est_monthly_savings_usd);
  const opportunities = findings.filter((f) => f.status === group);
  const potential = repos.reduce((sum, rv) => sum + possibleSavings(dashboard!, rv.repository.id), 0);
  const measured = repos.reduce((sum, rv) => sum + confirmedSavings(dashboard!, rv.repository.id), 0);
  const open = findings.filter((f) => f.status === "open").length;
  const priced = findings.some(
    (f) => f.est_monthly_savings_usd > 0 && ["open", "pr_created"].includes(f.status),
  );
  const measuredCount = dashboard?.realized_savings?.filter((r) => repoMap.has(r.repo_id)).length || 0;
  const metrics = [
    {
      title: "Potential savings",
      value: priced ? money(potential) : "—",
      unit: priced ? "/mo" : "",
      icon: TrendingDown,
      note: priced ? "Open estimates may overlap" : "No priced findings yet",
    },
    {
      title: "Measured savings",
      value: measuredCount ? money(measured) : "—",
      unit: measuredCount ? "/mo" : "",
      icon: CircleCheck,
      note: measuredCount ? "Based on post-merge samples" : "Awaiting post-merge samples",
    },
    {
      title: "Open findings",
      value: open,
      unit: "",
      icon: FileSearch,
      note: `Across ${repos.length} repositor${repos.length === 1 ? "y" : "ies"}`,
    },
  ];
  return (
    <>
      <header className="page-bar">
        <div className="page-bar-row">
          <div>
            <div className="page-title">
              <h1>Overview</h1>
              {hasSamples && hasLive ? (
                <select
                  className="view-select"
                  aria-label="Workspace data"
                  value={sampleMode ? "sample" : "live"}
                  onChange={(e) => setSamples(e.target.value === "sample")}
                >
                  <option value="live">My repositories</option>
                  <option value="sample">Sample data</option>
                </select>
              ) : sampleMode ? (
                <span className="sample-badge">Sample data</span>
              ) : null}
            </div>
            <p className="summary">
              {sampleMode
                ? "Explore two example repositories. All runs and pull requests here are simulated."
                : "Review recent runner usage and prioritize workflow changes."}
            </p>
          </div>
          <div className="actions">
            <Link href="/audit" className="btn">
              <FileSearch size={15} /> Review YAML
            </Link>
            <button className="btn btn-primary" type="button" onClick={() => dialog.current?.showModal()}>
              <Plus size={16} />
              Scan repository
            </button>
          </div>
        </div>
      </header>
      <div className="page-body">
        {loading ? (
          <p className="muted" role="status">
            Loading your workspace…
          </p>
        ) : error ? (
          <div className="card empty-state">
            <h2>Workspace unavailable</h2>
            <p>{error}</p>
            <button type="button" className="btn" onClick={() => void refresh()}>
              Retry
            </button>
          </div>
        ) : !repos.length ? (
          <div className="card empty-state">
            <h2>Review your first workflow</h2>
            <p>Scan a public GitHub repository or paste your Actions YAML for a read-only check.</p>
            <Link className="btn btn-primary" href="/audit">
              Try a workflow <ArrowRight size={15} />
            </Link>
          </div>
        ) : (
          <>
            <div className="spend-hero">
              {metrics.map(({ title, value, unit, icon: Icon, note }) => (
                <div className="card spend-card" key={title}>
                  <div className="metric-top">
                    <div className="metric-label">{title}</div>
                    <span className="metric-icon">
                      <Icon size={17} />
                    </span>
                  </div>
                  <div className="metric-value">
                    {value}
                    <small>{unit}</small>
                  </div>
                  <p className="metric-note">{note}</p>
                </div>
              ))}
            </div>
            <div className="workspace-grid">
              <UsageChart repos={repos} />
              <section className="card repo-stack">
                <div className="section-head">
                  <h2>
                    <FolderGit2 size={16} />
                    Repositories
                  </h2>
                  <span>{repos.length}</span>
                </div>
                {repos.map((rv) => {
                  const { owner, name } = splitRepo(rv.repository.full_name);
                  return (
                    <Link
                      key={rv.repository.id}
                      className="repo-tile"
                      href={repoHref(rv.repository.full_name)}
                    >
                      <div className="repo-id">
                        <span className="repo-avatar">
                          <GitHubMark size={18} />
                        </span>
                        <div className="repo-details">
                          <div className="repo-name">{name}</div>
                          <div className="repo-owner">
                            {owner} · {openIssueCount(dashboard!, rv.repository.id)} open
                          </div>
                        </div>
                      </div>
                      <div className="repo-side">
                        <div className="repo-save">
                          {rv.workflow_count === 0 ? (
                            "No workflows"
                          ) : possibleSavings(dashboard!, rv.repository.id) > 0 ? (
                            <>
                              {money(possibleSavings(dashboard!, rv.repository.id))}
                              <small>/mo</small>
                            </>
                          ) : (
                            "Unpriced"
                          )}
                        </div>
                        <span className={rv.near_ten_gb_cliff ? "cache-label warn-text" : "cache-label"}>
                          {rv.cache_entry_count
                            ? `${rv.cache_active_gb.toFixed(1)} GB cached`
                            : "No cache data"}
                        </span>
                      </div>
                    </Link>
                  );
                })}
                <button type="button" className="scan-inline" onClick={() => dialog.current?.showModal()}>
                  Scan a repository <ArrowUpRight size={15} />
                </button>
              </section>
            </div>
            <section className="card issue-list priority">
              <div className="section-head">
                <h2>
                  Findings<span className="count-chip">{opportunities.length}</span>
                </h2>
                <div className="segment">
                  {[
                    ["open", "Open"],
                    ["pr_created", "In review"],
                    ["snoozed", "Later"],
                    ["resolved", "Resolved"],
                  ].map(([id, label]) => (
                    <button type="button" key={id} aria-pressed={group === id} onClick={() => setGroup(id)}>
                      {label}
                    </button>
                  ))}
                </div>
              </div>
              {opportunities.length === 0 ? (
                <div className="empty-inline">No findings in this view.</div>
              ) : (
                opportunities.map((f) => {
                  const repo = repoMap.get(f.repo_id)!.repository;
                  const Icon =
                    group === "pr_created"
                      ? GitPullRequest
                      : group === "snoozed"
                        ? Clock3
                        : group === "resolved"
                          ? CircleCheck
                          : TrendingDown;
                  return (
                    <Link
                      key={f.id}
                      className="priority-row"
                      href={repoHref(repo.full_name, `/issues/${encodeURIComponent(f.id)}`)}
                    >
                      <span className="priority-icon">
                        <Icon size={17} />
                      </span>
                      <div>
                        <div className="issue-title">{displayTitle(f)}</div>
                        <div className="issue-file">
                          {splitRepo(repo.full_name).name} · {workflowFile(f.workflow_path)}
                          {f.job_id ? ` / ${f.job_id}` : ""}
                        </div>
                      </div>
                      <span className="evidence-label">
                        {f.evidence?.sampled_runs_count
                          ? `${f.evidence.sampled_runs_count} samples`
                          : "Static check"}
                      </span>
                      <strong className="issue-save">
                        {f.est_monthly_savings_usd > 0
                          ? `${money(f.est_monthly_savings_usd)}/mo`
                          : f.est_monthly_mins_saved > 0
                            ? `${f.est_monthly_mins_saved} min/mo`
                            : "Unpriced"}
                      </strong>
                      <ChevronRight size={16} />
                    </Link>
                  );
                })
              )}
            </section>
          </>
        )}
      </div>
      <dialog
        className="add-repo-dialog"
        ref={dialog}
        aria-labelledby="scan-heading"
        onClose={() => {
          if (params.has("add")) router.replace("/app");
        }}
        onCancel={(e) => {
          if (adding) e.preventDefault();
        }}
      >
        <form onSubmit={addRepository}>
          <div className="dialog-title">
            <h2 id="scan-heading">Scan a repository</h2>
            <button
              type="button"
              disabled={adding}
              aria-label="Close"
              onClick={() => dialog.current?.close()}
            >
              <X size={18} />
            </button>
          </div>
          <p>
            Read workflows and recent runs from a public GitHub repository
            {session.oauth_required ? " you own or administer" : ""}. This scan makes no changes on GitHub.
          </p>
          <label htmlFor="repo-name">Repository name or URL</label>
          <input
            autoFocus
            className="input"
            id="repo-name"
            value={slug}
            onChange={(e) => setSlug(e.target.value)}
            placeholder="owner/repository"
            required
            autoComplete="off"
            disabled={adding}
          />
          {addError && (
            <p className="add-error" role="alert">
              {addError}
            </p>
          )}
          <button className="btn btn-primary" disabled={adding}>
            <GitHubMark size={16} />
            {adding ? "Reading workflows and runs…" : "Scan repository"}
          </button>
          <Link className="muted" href="/audit">
            Or paste a private workflow <ArrowRight size={14} />
          </Link>
        </form>
      </dialog>
    </>
  );
}
