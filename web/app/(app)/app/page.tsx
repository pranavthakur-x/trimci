"use client";

import Link from "next/link";
import { Suspense, useEffect, useRef, useState } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import {
  ArrowUpRight,
  ChevronRight,
  CircleCheck,
  Clock3,
  FileSearch,
  FolderGit2,
  GitPullRequest,
  Loader2,
  SlidersHorizontal,
  TrendingDown,
} from "lucide-react";
import { GitHubMark } from "@/components/Brand";
import { RepoSelector } from "@/components/RepoSelector";
import { UsageChart } from "@/components/UsageChart";
import { useWorkspace } from "@/components/WorkspaceProvider";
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
import { startGitHubConnect } from "@/lib/github-connect";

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
  const { session, dashboard, loading, error, refresh, showToast } = useWorkspace();
  const [group, setGroup] = useState("open");
  const [samples, setSamples] = useState(false);
  const [connecting, setConnecting] = useState(false);
  const [modalOpen, setModalOpen] = useState(false);
  const dialog = useRef<HTMLDialogElement>(null);

  const isGitHubConnected = Boolean(session.oauth_required && session.signed_in);
  const all = dashboard?.repositories || [];
  const hasLive = all.some((rv) => !rv.is_sample);
  const hasSamples = all.some((rv) => rv.is_sample);
  const sampleMode = hasSamples && (!hasLive || samples);
  const repos = all
    .filter((rv) => rv.is_sample === sampleMode)
    .sort(
      (a, b) => possibleSavings(dashboard!, b.repository.id) - possibleSavings(dashboard!, a.repository.id),
    );

  // Open repository selector modal when requested via ?select_repos=1 or ?add=1 (unless inline selector is already shown)
  const inlineSelectorActive = !loading && !error && repos.length === 0;
  useEffect(() => {
    const wantsModal = params.get("select_repos") === "1" || params.get("add") === "1";
    if (!loading && wantsModal && !inlineSelectorActive && !dialog.current?.open) {
      setModalOpen(true);
      dialog.current?.showModal();
    }
  }, [params, loading, inlineSelectorActive]);

  function openRepoPicker() {
    if (inlineSelectorActive) return;
    setModalOpen(true);
    dialog.current?.showModal();
  }

  function closeRepoPicker() {
    dialog.current?.close();
    setModalOpen(false);
  }

  async function onConnectClick() {
    setConnecting(true);
    try {
      await startGitHubConnect(session, "install");
    } catch (err) {
      setConnecting(false);
      showToast(err instanceof Error ? err.message : "Could not connect to GitHub");
    }
  }

  if (session.oauth_required && !session.signed_in) {
    return (
      <div className="page-body">
        <div className="card empty-state" style={{ maxWidth: 520 }}>
          <h2>Connect your GitHub workspace</h2>
          <p>
            Sign in with GitHub to view your installed repositories, check where TrimCI should run, and
            inspect verified workflow diffs.
          </p>
          <button
            type="button"
            className="btn btn-primary"
            onClick={() => void onConnectClick()}
            disabled={connecting}
          >
            <GitHubMark size={16} />
            {connecting ? "Connecting…" : "Continue with GitHub"}
          </button>
        </div>
      </div>
    );
  }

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
                ? "Exploring two simulated sample repositories. Connect GitHub anytime to pick your own repositories."
                : repos.length === 0
                  ? "Check the GitHub repositories where you want TrimCI to run."
                  : "Review recent runner usage and prioritize workflow changes across your checked repositories."}
            </p>
          </div>
          <div className="actions">
            <Link href="/audit" className="btn">
              <FileSearch size={15} /> Review YAML
            </Link>
            {isGitHubConnected ? (
              !inlineSelectorActive ? (
                <button className="btn btn-primary" type="button" onClick={openRepoPicker}>
                  <SlidersHorizontal size={15} />
                  Select repositories
                </button>
              ) : null
            ) : (
              <>
                <button className="btn" type="button" onClick={openRepoPicker}>
                  Scan public repo
                </button>
                <button
                  className="btn btn-primary"
                  type="button"
                  onClick={() => void onConnectClick()}
                  disabled={connecting}
                >
                  <GitHubMark size={16} />
                  {connecting ? "Connecting…" : "Connect GitHub"}
                </button>
              </>
            )}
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
          <RepoSelector
            variant="inline"
            onSaved={() => {
              if (params.has("select_repos") || params.has("add")) router.replace("/app");
            }}
          />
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
                  const isScanning = rv.repository.backfill_status === "scanning";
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
                            {owner} ·{" "}
                            {isScanning
                              ? "Scanning workflows…"
                              : `${openIssueCount(dashboard!, rv.repository.id)} open`}
                          </div>
                        </div>
                      </div>
                      <div className="repo-side">
                        {isScanning ? (
                          <span className="scanning-pill">
                            <Loader2 size={12} className="spin-icon" aria-hidden="true" />
                            Scanning
                          </span>
                        ) : (
                          <>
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
                          </>
                        )}
                      </div>
                    </Link>
                  );
                })}
                <button type="button" className="scan-inline" onClick={openRepoPicker}>
                  {isGitHubConnected ? "Check or uncheck repositories" : "Connect GitHub repositories"}
                  <ArrowUpRight size={15} />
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
        className="repo-picker-dialog"
        ref={dialog}
        aria-labelledby="repo-picker-modal-heading"
        onClose={() => {
          setModalOpen(false);
          if (params.has("add") || params.has("select_repos")) router.replace("/app");
        }}
      >
        {modalOpen ? (
          <RepoSelector
            variant="modal"
            headingId="repo-picker-modal-heading"
            onClose={closeRepoPicker}
            onSaved={() => {
              setSamples(false);
            }}
          />
        ) : null}
      </dialog>
    </>
  );
}
