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
  Globe,
  Loader2,
  SlidersHorizontal,
  TrendingDown,
} from "lucide-react";
import { goals, type Goal } from "@/components/WorkflowEvidence";
import { RecentScans, startScan } from "@/components/PublicScans";
import { GitHubMark } from "@/components/Brand";
import { RepoSelector } from "@/components/RepoSelector";
import { SharedDependencies } from "@/components/SharedDependencies";
import { UsageChart } from "@/components/UsageChart";
import { useWorkspace } from "@/components/WorkspaceProvider";
import {
  confirmedSavings,
  displayTitle,
  findingImpact,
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
  const { session, dashboard, loading, error, refresh, showToast } =
    useWorkspace();
  const [group, setGroup] = useState("open");
  const [connecting, setConnecting] = useState(false);
  const [modalOpen, setModalOpen] = useState(false);
  const [publicRepoInput, setPublicRepoInput] = useState("");
  const [autoGoal, setAutoGoal] = useState<Goal | "">("");
  const [addingPublic, setAddingPublic] = useState(false);
  const dialog = useRef<HTMLDialogElement>(null);

  async function onAddPublicRepo(slugOverride?: string) {
    const target = (slugOverride ?? publicRepoInput).trim();
    if (!target || addingPublic) return;
    setAddingPublic(true);
    try {
      const scan = await startScan(target, autoGoal || undefined);
      setAutoGoal("");
      router.push("/app/scans/" + scan.scan_id);
    } catch (err) {
      showToast(
        err instanceof Error ? err.message : "Could not add public repository",
      );
    } finally {
      setAddingPublic(false);
    }
  }

  const isGitHubConnected = Boolean(
    session.github_configured && session.signed_in,
  );
  const canManage =
    session.workspace?.role === "owner" || session.workspace?.role === "admin";
  const all = dashboard?.repositories || [];
  const repos = [...all].sort(
    (a, b) =>
      possibleSavings(dashboard!, b.repository.id) -
      possibleSavings(dashboard!, a.repository.id),
  );

  useEffect(() => {
    const wantsModal =
      params.get("select_repos") === "1" || params.get("add") === "1";
    if (canManage && !loading && wantsModal && !dialog.current?.open) {
      setModalOpen(true);
      dialog.current?.showModal();
    }
  }, [params, loading, canManage]);

  function openRepoPicker() {
    if (!canManage) return;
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
      showToast(
        err instanceof Error ? err.message : "Could not connect to GitHub",
      );
    }
  }

  if (!session.signed_in) {
    return (
      <div className="page-body">
        <div className="card empty-state" style={{ maxWidth: 520 }}>
          <h2>Connect your GitHub workspace</h2>
          <p>
            Sign in with GitHub to view your installed repositories, check where
            TrimCI should run, and inspect verified workflow diffs.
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
  const potential = repos.reduce(
    (sum, rv) => sum + possibleSavings(dashboard!, rv.repository.id),
    0,
  );
  const measured = repos.reduce(
    (sum, rv) => sum + confirmedSavings(dashboard!, rv.repository.id),
    0,
  );
  const open = findings.filter((f) => f.status === "open").length;
  const priced = findings.some(
    (f) =>
      f.est_monthly_savings_usd > 0 &&
      ["open", "pr_created"].includes(f.status),
  );
  const measuredCount =
    dashboard?.realized_savings?.filter((r) => repoMap.has(r.repo_id)).length ||
    0;
  const metrics = [
    {
      title: "Potential savings",
      value: priced ? money(potential) : "—",
      unit: priced ? "/mo" : "",
      icon: TrendingDown,
      note: priced ? "Open estimates may overlap" : "No priced findings yet",
    },
    {
      title: "Projected cost change",
      value: measuredCount ? money(measured) : "—",
      unit: measuredCount ? "/mo" : "",
      icon: CircleCheck,
      note: measuredCount
        ? "Based on post-merge samples"
        : "Awaiting post-merge samples",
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
            </div>
            <p className="summary">
              {repos.length === 0
                ? session.github_app_configured
                  ? "Choose the GitHub repositories where you want TrimCI to run."
                  : "Review workflow files and monitor repository evidence."
                : "Review recent runner usage and prioritize workflow changes across your repositories."}
            </p>
          </div>
          <div className="actions">
            <Link href="/audit" className="btn">
              <FileSearch size={15} /> Review YAML
            </Link>
            {canManage && repos.length > 0 && (
              <button
                className="btn btn-primary"
                type="button"
                onClick={openRepoPicker}
              >
                <SlidersHorizontal size={15} /> Select repositories
              </button>
            )}
          </div>
        </div>
      </header>

      <div className="page-body">
        {canManage && !loading && !error && (
          <section
            className="card"
            style={{
              padding: "14px 16px",
              marginBottom: 16,
              display: "flex",
              flexWrap: "wrap",
              alignItems: "center",
              justifyContent: "space-between",
              gap: 12,
            }}
          >
            <div style={{ display: "flex", alignItems: "center", gap: 10 }}>
              <Globe size={16} className="muted" />
              <div>
                <div style={{ fontWeight: 600, fontSize: 13.5 }}>
                  Test any public GitHub repository (read-only)
                </div>
                <div className="muted" style={{ fontSize: 12 }}>
                  Inspect workflow runs, step timings, and AI investigation options
                  without installing the GitHub App.
                </div>
              </div>
            </div>
            <form
              onSubmit={(e) => {
                e.preventDefault();
                void onAddPublicRepo();
              }}
              style={{
                display: "flex",
                flexWrap: "wrap",
                alignItems: "center",
                gap: 8,
                flex: "1 1 340px",
                justifyContent: "flex-end",
              }}
            >
              <input
                type="text"
                className="input"
                placeholder="owner/repo or https://github.com/owner/repo"
                value={publicRepoInput}
                onChange={(e) => setPublicRepoInput(e.target.value)}
                disabled={addingPublic}
                style={{ minWidth: 240, flex: "1 1 240px", maxWidth: 360 }}
              />
              <button
                type="submit"
                className="btn btn-primary"
                disabled={addingPublic || !publicRepoInput.trim()}
              >
                {addingPublic ? (
                  <>
                    <Loader2 size={14} className="spin" /> Starting scan…
                  </>
                ) : (
                  <>
                    Analyze public repo <ArrowUpRight size={14} />
                  </>
                )}
              </button>
            </form>
            {canManage && <label style={{ width: "100%", fontSize: 13 }}>
              Automatic AI on the first workflow{" "}
              <select value={autoGoal} disabled={addingPublic || !session.workspace?.credits}
                onChange={e => setAutoGoal(e.target.value as Goal | "")}>
                <option value="">Off · Free scan</option>
                {Object.entries(goals).map(([value, label]) => <option key={value} value={value}>{label} · up to 1 credit</option>)}
              </select>
              {autoGoal && <p>This scan may send anonymous job timings and workflow counts to the configured model. Only a verified result costs one credit.</p>}
            </label>}
            <div
              style={{
                width: "100%",
                display: "flex",
                flexWrap: "wrap",
                alignItems: "center",
                gap: 6,
                fontSize: 12,
              }}
            >
              <span className="muted">Try:</span>
              {["cli/cli", "pallets/flask", "fastapi/fastapi"].map((sample) => (
                <button
                  key={sample}
                  type="button"
                  className="btn"
                  style={{ padding: "3px 9px", fontSize: 12 }}
                  disabled={addingPublic}
                  onClick={() => void onAddPublicRepo(sample)}
                >
                  {sample}
                </button>
              ))}
            </div>
          </section>
        )}
        {session.workspace && <RecentScans key={session.workspace.id} />}
        {loading ? (
          <p className="muted" role="status">
            Loading your workspace…
          </p>
        ) : error ? (
          <div className="card empty-state">
            <h2>Workspace unavailable</h2>
            <p>{error}</p>
            <button
              type="button"
              className="btn"
              onClick={() => void refresh()}
            >
              Retry
            </button>
          </div>
        ) : !repos.length ? (
          <div className="card empty-state overview-empty">
            <span className="overview-empty-icon">
              <FolderGit2 size={22} />
            </span>
            <h2>No repositories connected</h2>
            <p>
              {canManage
                ? "Choose the GitHub repositories you want to investigate and monitor."
                : "An organization admin can select repositories for this workspace."}
            </p>
            {canManage && (
              <button
                type="button"
                className="btn btn-primary"
                onClick={openRepoPicker}
              >
                Select repositories <ArrowUpRight size={14} />
              </button>
            )}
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
                <div className="repo-list-scroll">
                  {repos.map((rv) => {
                    const { owner, name } = splitRepo(rv.repository.full_name);
                    const recommendations =
                      rv.validation_checks?.filter((c) => c.status !== "pass")
                        .length ?? 0;
                    const isScanning =
                      rv.repository.backfill_status === "scanning";
                    return (
                      <div key={rv.repository.id} className="repo-tile">
                        <Link
                          className="repo-tile-main"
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
                                <Loader2
                                  size={12}
                                  className="spin-icon"
                                  aria-hidden="true"
                                />
                                Scanning
                              </span>
                            ) : (
                              <>
                                <div className="repo-save">
                                  {rv.workflow_count === 0 ? (
                                    "No workflows"
                                  ) : possibleSavings(
                                      dashboard!,
                                      rv.repository.id,
                                    ) > 0 ? (
                                    <>
                                      {money(
                                        possibleSavings(
                                          dashboard!,
                                          rv.repository.id,
                                        ),
                                      )}
                                      <small>/mo</small>
                                    </>
                                  ) : openIssueCount(
                                      dashboard!,
                                      rv.repository.id,
                                    ) > 0 ? (
                                    `${openIssueCount(dashboard!, rv.repository.id)} ${openIssueCount(dashboard!, rv.repository.id) === 1 ? "fix" : "fixes"}`
                                  ) : recommendations ? (
                                    `${recommendations} to review`
                                  ) : (
                                    "No open fixes"
                                  )}
                                </div>
                                <span
                                  className={
                                    rv.near_ten_gb_cliff
                                      ? "cache-label warn-text"
                                      : "cache-label"
                                  }
                                >
                                  {rv.cache_entry_count
                                    ? `${rv.cache_active_gb.toFixed(1)} GB cached`
                                    : "No cache data"}
                                </span>
                              </>
                            )}
                          </div>
                        </Link>
                      </div>
                    );
                  })}
                </div>
                {canManage && (
                  <button
                    type="button"
                    className="scan-inline"
                    onClick={openRepoPicker}
                  >
                    {isGitHubConnected
                      ? "Check or uncheck repositories"
                      : "Connect GitHub repositories"}
                    <ArrowUpRight size={15} />
                  </button>
                )}
              </section>
            </div>
            <SharedDependencies
              items={dashboard?.shared_dependencies}
              repos={repoMap}
              findings={findings}
            />
            <section className="card issue-list priority">
              <div className="section-head">
                <h2>
                  Findings
                  <span className="count-chip">{opportunities.length}</span>
                </h2>
                <div className="segment">
                  {[
                    ["open", "Open"],
                    ["pr_created", "In review"],
                    ["snoozed", "Later"],
                    ["resolved", "Resolved"],
                  ].map(([id, label]) => (
                    <button
                      type="button"
                      key={id}
                      aria-pressed={group === id}
                      onClick={() => setGroup(id)}
                    >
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
                  const impact = findingImpact(f, repo.is_private);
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
                      href={repoHref(
                        repo.full_name,
                        `/issues/${encodeURIComponent(f.id)}`,
                      )}
                    >
                      <span className="priority-icon">
                        <Icon size={17} />
                      </span>
                      <div>
                        <div className="issue-title">{displayTitle(f)}</div>
                        <div className="issue-file">
                          {splitRepo(repo.full_name).name} ·{" "}
                          {workflowFile(f.workflow_path)}
                          {f.job_id ? ` / ${f.job_id}` : ""}
                        </div>
                      </div>
                      <span className="evidence-label">
                        {impact.categories[0]?.label || "Efficiency"}
                      </span>
                      <strong
                        className={`issue-save${!impact.isPriced ? " is-benefit" : ""}`}
                      >
                        {impact.rowBadge}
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
          if (params.has("add") || params.has("select_repos"))
            router.replace("/app");
        }}
      >
        {modalOpen && canManage ? (
          <RepoSelector
            key={session.workspace?.id}
            variant="modal"
            headingId="repo-picker-modal-heading"
            onClose={closeRepoPicker}
            onSaved={() => {}}
          />
        ) : null}
      </dialog>
    </>
  );
}
