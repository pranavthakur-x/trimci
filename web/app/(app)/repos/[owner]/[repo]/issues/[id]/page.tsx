"use client";

import { DraftApproval } from "@/components/DraftApproval";
import Link from "next/link";
import { useParams } from "next/navigation";
import {
  Check,
  CheckCircle2,
  Clock,
  Clock3,
  Database,
  DollarSign,
  FileCode2,
  HardDrive,
  ShieldCheck,
  X,
} from "lucide-react";
import { motion } from "motion/react";
import { ChatPanel } from "@/components/ChatPanel";
import { ReplayEvidence } from "@/components/RunEvidence";
import { replayReviewReason, runEvidenceEnabled } from "@/lib/runEvidence";
import { DiffView } from "@/components/DiffView";
import { SPRING_SNAPPY } from "@/components/MotionPrimitives";
import { useWorkspace } from "@/components/WorkspaceProvider";
import { api } from "@/lib/api";
import type { ImpactCategory } from "@/lib/copy";
import {
  displayTitle,
  findRepo,
  findingImpact,
  repoFindings,
  repoHref,
  splitRepo,
  statusTitle,
  workflowFile,
} from "@/lib/format";
import type { Dashboard, Finding, OptimizationPR } from "@/lib/types";

function prStep(pr: OptimizationPR) {
  if (pr.state === "open_ready") return "Ready to merge";
  if (pr.state === "merged") return "Merged";
  if (pr.state === "draft" && pr.benchmark_status === "pass1_priming")
    return "Preparing the cache";
  return "Checking CI";
}

function ImpactIcon({ category }: { category: ImpactCategory }) {
  switch (category) {
    case "money":
      return <DollarSign size={13} aria-hidden="true" />;
    case "time":
      return <Clock size={13} aria-hidden="true" />;
    case "cache":
      return <Database size={13} aria-hidden="true" />;
    case "storage":
      return <HardDrive size={13} aria-hidden="true" />;
    case "guardrail":
      return <ShieldCheck size={13} aria-hidden="true" />;
  }
}

export default function IssuePage() {
  const params = useParams<{ owner: string; repo: string; id: string }>();
  const { dashboard, session, error, loading, setDashboard, showToast } =
    useWorkspace();

  if (loading || !dashboard)
    return (
      <div className="page-body">
        <p className="muted">{error || "Loading…"}</p>
      </div>
    );
  const rv = findRepo(
    dashboard,
    decodeURIComponent(params.owner),
    decodeURIComponent(params.repo),
  );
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
            <Link href={repoHref(rv.repository.full_name)}>
              {splitRepo(rv.repository.full_name).name}
            </Link>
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
  const pr =
    (dashboard.prs || []).find((p) => p.finding_id === findingID) || null;
  const evidence = finding.evidence;
  const isReplay = finding.rule_id === "CONCURRENCY_CANCEL";
  const impact = findingImpact(finding, rv.repository.is_private);
  const reviewReason = replayReviewReason(evidence.replay);
  const canPreviewReplay =
    runEvidenceEnabled && evidence.replay && evidence.replay.overlaps > 0 &&
    !reviewReason && finding.unified_diff_preview;
  const verificationSteps = isReplay && !canPreviewReplay
    ? [
        "Review whether deployment, publishing, migrations or cleanup work must finish.",
        "Check the existing concurrency policy and required checks before making changes.",
      ]
    : impact.validationSteps;

  async function runAction(action: string) {
    if (!session.workspace || session.workspace.role === "viewer") return;
    try {
      const dash = await api<Dashboard>("/api/v1/findings/action", {
        method: "POST",
        body: JSON.stringify({ finding_id: findingID, action }),
      });
      setDashboard(dash);
    } catch (err) {
      showToast(
        err instanceof Error ? err.message : "Could not update this issue",
      );
    }
  }

  return (
    <>
      <header className="page-bar">
        <nav className="crumbs">
          <Link href="/app">Overview</Link>
          <span>/</span>
          <Link href={repoHref(rv.repository.full_name)}>
            {splitRepo(rv.repository.full_name).name}
          </Link>
          <span>/</span>
          <Link href={repoHref(rv.repository.full_name)}>Issues</Link>
        </nav>
        <div className="page-bar-row">
          <div>
            <h1>{displayTitle(finding)}</h1>
            <div className="issue-meta-strip">
              <span className="issue-meta-pill">
                <span
                  className={`status-dot status-${finding.status}`}
                  aria-hidden="true"
                />
                {statusTitle(finding.status)}
              </span>
              <span className="issue-meta-pill mono">
                <FileCode2 size={13} aria-hidden="true" />
                {workflowFile(finding.workflow_path)}
                {finding.job_id ? ` · ${finding.job_id}` : ""}
              </span>
              <span className="issue-meta-pill">
                {rv.repository.is_private ? "Private repo" : "Public repo"}
              </span>
              {pr ? (
                <a
                  className="issue-meta-pill issue-pr-link"
                  href={`https://github.com/${rv.repository.full_name}/pull/${pr.github_pr_number}`}
                  target="_blank"
                  rel="noreferrer"
                >
                  PR #{pr.github_pr_number} · {prStep(pr)} ↗
                </a>
              ) : null}
            </div>
          </div>
          {session.workspace && session.workspace.role !== "viewer" && (
            <IssueActions finding={finding} onAction={runAction} />
          )}
        </div>
      </header>

      <div className="page-body issue-layout">
        <div className="issue-main">
          {isReplay ? (
            runEvidenceEnabled ? (
              <ReplayEvidence repo={rv.repository.full_name} finding={finding} />
            ) : (
              <p className="muted">Run evidence is currently unavailable.</p>
            )
          ) : (
            <>
              <section className="card impact-card">
                <div className="impact-pills">
                  {impact.categories.map((cat) => (
                    <span
                      key={cat.key}
                      className={`impact-pill impact-${cat.key}`}
                    >
                      <ImpactIcon category={cat.key} />
                      {cat.label}
                    </span>
                  ))}
                </div>
                <h2 className="impact-headline">{impact.headline}</h2>
                <p className="impact-subline">{impact.subline}</p>

                <div className="impact-metrics-grid">
                  <div className="impact-metric-box">
                    <span className="impact-metric-label">Time saved</span>
                    <strong className="impact-metric-val">
                      {impact.timeMetric}
                    </strong>
                    <small className="impact-metric-note">
                      {impact.timeNote}
                    </small>
                  </div>
                  <div className="impact-metric-box">
                    <span className="impact-metric-label">Money saved</span>
                    <strong className="impact-metric-val">
                      {impact.moneyMetric}
                    </strong>
                    <small className="impact-metric-note">
                      {impact.moneyNote}
                    </small>
                  </div>
                  <div className="impact-metric-box">
                    <span className="impact-metric-label">
                      Cache &amp; guardrail
                    </span>
                    <strong className="impact-metric-val">
                      {impact.cacheMetric}
                    </strong>
                    <small className="impact-metric-note">
                      {impact.cacheNote}
                    </small>
                  </div>
                </div>
              </section>

              <div className="evidence">
                <h2>Evidence &amp; scope</h2>
                <p>
                  {evidence.summary.replaceAll("`", "") ||
                    "Based on workflow configuration."}
                </p>
                <div>
                  <span>{finding.confidence} confidence</span>
                  {evidence.sampled_runs_count > 0 ? (
                    <span>
                      {evidence.sampled_runs_count} sampled runs over{" "}
                      {evidence.observation_days}{" "}
                      {evidence.observation_days === 1 ? "day" : "days"}
                    </span>
                  ) : (
                    <span>
                      Static workflow AST check (0 recent runs sampled)
                    </span>
                  )}
                  {!!evidence.baseline_p50_seconds && (
                    <span>
                      Median duration {evidence.baseline_p50_seconds}s
                    </span>
                  )}
                </div>
                {evidence.evidence_run_ids?.length ? (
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
            </>
          )}
          {pr ? <PRProgressBar pr={pr} /> : null}

          {(!isReplay || canPreviewReplay) && (
            <div id={isReplay ? "cancellation-preview" : undefined}>
              <DiffView
                diffText={finding.unified_diff_preview}
                workflowPath={finding.workflow_path}
                copyPrimary={true}
                onCopied={(msg) => showToast(msg)}
              />
            </div>
          )}

          {session.workspace?.role === "owner" && !pr && !isReplay && finding.status === "open" && finding.unified_diff_preview && !!rv.repository.installation_id && (
            <DraftApproval key={session.workspace.id + findingID} repo={rv.repository.id} finding={findingID} />
          )}

          {(!isReplay || runEvidenceEnabled) && (
            <section className="card validation-guide-card">
              <div className="validation-guide-head">
                <h2>
                  <ShieldCheck size={16} aria-hidden="true" />
                  {isReplay ? "How to verify" : "Pre-merge validation checklist"}
                </h2>
                <span className="validation-std-pill">{impact.standard}</span>
              </div>
              <ul className="validation-steps-list">
                {verificationSteps.map((step) => (
                  <li key={step}>
                    <CheckCircle2 size={14} aria-hidden="true" />
                    <span>{step}</span>
                  </li>
                ))}
              </ul>
            </section>
          )}
        </div>

        <aside className="issue-rail">
          <ChatPanel findingId={findingID} onError={showToast} />
        </aside>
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
        <motion.span
          initial={{ width: 0 }}
          animate={{ width: `${pct}%` }}
          transition={SPRING_SNAPPY}
        />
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
  finding,
  onAction,
}: {
  finding: Finding;
  onAction: (action: string) => Promise<void>;
}) {
  return (
    <div className="actions">
      {finding.status === "open" && (
        <>
          <button
            type="button"
            className="btn"
            onClick={() => void onAction("snooze_30d")}
          >
            <Clock3 size={15} />
            Later
          </button>
          <button
            type="button"
            className="btn"
            onClick={() => void onAction("ignore")}
          >
            <X size={15} />
            Dismiss
          </button>
        </>
      )}
      {(finding.status === "snoozed" || finding.status === "ignored") && (
        <button
          type="button"
          className="btn btn-primary"
          onClick={() => void onAction("reopen")}
        >
          Reopen
        </button>
      )}
    </div>
  );
}
