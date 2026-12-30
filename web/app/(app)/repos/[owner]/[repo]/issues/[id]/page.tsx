"use client";

import Link from "next/link";
import { useParams } from "next/navigation";
import { Check, Clock3, GitPullRequest, X } from "lucide-react";
import { motion } from "motion/react";
import { ChatPanel } from "@/components/ChatPanel";
import { DiffView } from "@/components/DiffView";
import { SPRING_SNAPPY } from "@/components/MotionPrimitives";
import { useWorkspace } from "@/components/WorkspaceProvider";
import { api } from "@/lib/api";
import {
  displayTitle,
  findRepo,
  issueSummary,
  money,
  repoFindings,
  repoHref,
  splitRepo,
  statusTitle,
  workflowFile,
} from "@/lib/format";
import type { Dashboard, Finding, OptimizationPR, RepoView } from "@/lib/types";

function prStep(pr: OptimizationPR) {
  if (pr.state === "open_ready") return "Ready to merge";
  if (pr.state === "merged") return "Merged";
  if (pr.state === "draft" && pr.benchmark_status === "pass1_priming") return "Preparing the cache";
  return "Checking CI";
}

export default function IssuePage() {
  const params = useParams<{ owner: string; repo: string; id: string }>();
  const { dashboard, session, error, loading, setDashboard, showToast } = useWorkspace();

  if (loading || !dashboard)
    return (
      <div className="page-body">
        <p className="muted">{error || "Loading…"}</p>
      </div>
    );
  const rv = findRepo(dashboard, decodeURIComponent(params.owner), decodeURIComponent(params.repo));
  if (!rv) {
    return (
      <>
        <header className="page-bar">
          <h1>Repository not found</h1>
        </header>
        <div className="page-body">
          <p className="muted">That repository is not in this workspace.</p>
        </div>
      </>
    );
  }
  const finding = repoFindings(dashboard, rv.repository.id).find(
    (f) => f.id === decodeURIComponent(params.id),
  );
  if (!finding) {
    return (
      <>
        <header className="page-bar">
          <nav className="crumbs">
            <Link href={repoHref(rv.repository.full_name)}>{splitRepo(rv.repository.full_name).name}</Link>
          </nav>
          <h1>Issue not found</h1>
        </header>
        <div className="page-body">
          <p className="muted">That issue is not in this repository.</p>
        </div>
      </>
    );
  }
  const findingID = finding.id;
  const pr = (dashboard.prs || []).find((p) => p.finding_id === findingID) || null;
  const evidence = finding.evidence;
  const savings = Number(finding.est_monthly_savings_usd || 0);
  const saveText =
    savings > 0
      ? `${money(savings)} per month`
      : Number(finding.est_pr_latency_saved_sec || 0) > 0
        ? `About ${finding.est_pr_latency_saved_sec} seconds less wait on each pull request`
        : "No monthly dollar savings estimated";

  async function runAction(action: string) {
    try {
      const dash = await api<Dashboard>("/api/v1/findings/action", {
        method: "POST",
        body: JSON.stringify({ finding_id: findingID, action }),
      });
      setDashboard(dash);
    } catch (err) {
      showToast(err instanceof Error ? err.message : "Could not update this issue");
    }
  }

  return (
    <>
      <header className="page-bar">
        <nav className="crumbs">
          <Link href="/app">Overview</Link>
          <span>/</span>
          <Link href={repoHref(rv.repository.full_name)}>{splitRepo(rv.repository.full_name).name}</Link>
          <span>/</span>
          <Link href={repoHref(rv.repository.full_name)}>Issues</Link>
        </nav>
        <div className="page-title">
          <h1>{displayTitle(finding)}</h1>
          {rv.is_sample && <span className="chip">Sample</span>}
        </div>
        {rv.is_sample && <p className="sample-note">This example uses simulated runs and pull requests.</p>}
      </header>
      <div className="page-body issue-layout">
        <div>
          <p className="issue-copy">{issueSummary(finding)}</p>
          <div className="evidence">
            <h2>Evidence</h2>
            <p>{evidence.summary.replaceAll("`", "") || "Based on workflow configuration."}</p>
            <div>
              <span>{finding.confidence} confidence</span>
              {evidence.sampled_runs_count > 0 ? (
                <span>
                  {evidence.sampled_runs_count} samples over {evidence.observation_days}{" "}
                  {evidence.observation_days === 1 ? "day" : "days"}
                </span>
              ) : (
                <span>Static check</span>
              )}
              {!!evidence.baseline_p50_seconds && (
                <span>Median duration {evidence.baseline_p50_seconds}s</span>
              )}
            </div>
            {!rv.is_sample && evidence.evidence_run_ids?.length ? (
              <div>
                {evidence.evidence_run_ids.slice(0, 5).map((run) => (
                  <a
                    key={run}
                    href={`https://github.com/${rv.repository.full_name}/actions/runs/${run}`}
                    target="_blank"
                    rel="noreferrer"
                  >
                    Run #{run} ↗
                  </a>
                ))}
              </div>
            ) : null}
          </div>
          {pr ? <PRProgressBar pr={pr} /> : null}
          <DiffView
            diffText={finding.unified_diff_preview}
            workflowPath={finding.workflow_path}
            copyPrimary={!rv.is_sample}
            onCopied={(msg) => showToast(msg)}
          />
        </div>
        <div className="issue-rail">
          <aside className="card issue-side">
            <dl>
              <div>
                <dt>Estimated savings</dt>
                <dd className="save-dd">{saveText}</dd>
              </div>
              <div>
                <dt>Workflow</dt>
                <dd>{workflowFile(finding.workflow_path)}</dd>
              </div>
              <div>
                <dt>Status</dt>
                <dd className="status-row">
                  <span className={`status-dot status-${finding.status}`} aria-hidden="true" />
                  {statusTitle(finding.status)}
                </dd>
              </div>
              {pr ? (
                <div>
                  <dt>Pull request</dt>
                  <dd>
                    {rv.is_sample ? (
                      <>#{pr.github_pr_number}</>
                    ) : (
                      <a
                        href={`https://github.com/${rv.repository.full_name}/pull/${pr.github_pr_number}`}
                        target="_blank"
                        rel="noreferrer"
                      >
                        #{pr.github_pr_number} ↗
                      </a>
                    )}{" "}
                    · {prStep(pr)}
                  </dd>
                </div>
              ) : null}
            </dl>
            <div className="side-divider" />
            <IssueActions rv={rv} finding={finding} pr={pr} onAction={runAction} />
          </aside>
          {session.ai_configured && <ChatPanel findingId={findingID} onError={showToast} />}
        </div>
      </div>
    </>
  );
}

function PRProgressBar({ pr }: { pr: OptimizationPR }) {
  const stepIdx =
    pr.state === "merged"
      ? 3
      : pr.state === "open_ready"
        ? 2
        : pr.benchmark_status === "pass1_priming"
          ? 0
          : 1;
  const labels = ["Draft", "CI check", "Ready", "Merged"];
  const pct = (stepIdx / (labels.length - 1)) * 100;

  return (
    <div className="card pr-stepper-card">
      <div className="pr-stepper-head">
        <span className="mono">PR #{pr.github_pr_number}</span>
        <span className="pr-stepper-state">{prStep(pr)}</span>
      </div>
      <div className="pr-stepper-track" aria-hidden="true">
        <motion.span initial={{ width: 0 }} animate={{ width: `${pct}%` }} transition={SPRING_SNAPPY} />
      </div>
      <div className="pr-stepper-labels">
        {labels.map((lbl, i) => (
          <span
            key={lbl}
            className={`pr-step-lbl${i <= stepIdx ? " is-done" : ""}${i === stepIdx ? " is-cur" : ""}`}
          >
            {i < stepIdx ? <Check size={11} aria-hidden="true" /> : null}
            {lbl}
          </span>
        ))}
      </div>
    </div>
  );
}

function IssueActions({
  rv,
  finding,
  pr,
  onAction,
}: {
  rv: RepoView;
  finding: Finding;
  pr: OptimizationPR | null;
  onAction: (action: string) => Promise<void>;
}) {
  const sample = rv.is_sample;
  return (
    <div>
      <div className="actions">
        {sample && finding.status === "open" ? (
          <>
            <button type="button" className="btn btn-primary" onClick={() => void onAction("open_draft_pr")}>
              <GitPullRequest size={15} aria-hidden="true" />
              Simulate draft PR
            </button>
            <button type="button" className="btn" onClick={() => void onAction("snooze_30d")}>
              <Clock3 size={15} aria-hidden="true" />
              Later
            </button>
            <button type="button" className="btn" onClick={() => void onAction("ignore")}>
              <X size={15} aria-hidden="true" />
              Dismiss
            </button>
          </>
        ) : null}
        {!sample && finding.status === "open" ? (
          <>
            <button type="button" className="btn" onClick={() => void onAction("snooze_30d")}>
              <Clock3 size={15} aria-hidden="true" />
              Later
            </button>
            <button type="button" className="btn" onClick={() => void onAction("ignore")}>
              <X size={15} aria-hidden="true" />
              Dismiss
            </button>
          </>
        ) : null}
        {finding.status === "snoozed" || finding.status === "ignored" ? (
          <button type="button" className="btn btn-primary" onClick={() => void onAction("reopen")}>
            Reopen
          </button>
        ) : null}
      </div>
      {sample && pr ? (
        <div className="actions" style={{ marginTop: 8 }}>
          {pr.state === "draft" ? (
            <button
              type="button"
              className="btn btn-primary"
              onClick={() => void onAction("simulate_ci_pass")}
            >
              {pr.benchmark_status === "pass1_priming" ? "Simulate warm run" : "Simulate CI pass"}
            </button>
          ) : null}
          {pr.state === "open_ready" ? (
            <button type="button" className="btn btn-primary" onClick={() => void onAction("merge_pr")}>
              Simulate merge
            </button>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
