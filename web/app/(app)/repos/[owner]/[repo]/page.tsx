"use client";

import Link from "next/link";
import { useParams } from "next/navigation";
import { useState } from "react";
import { Loader2 } from "lucide-react";
import { WorkflowChecks } from "@/components/WorkflowChecks";
import { RepoHeader } from "@/components/RepoHeader";
import { useWorkspace } from "@/components/WorkspaceProvider";
import { ISSUE_GROUPS } from "@/lib/copy";
import {
  displayTitle,
  findRepo,
  findingImpact,
  repoFindings,
  repoHref,
  workflowFile,
} from "@/lib/format";

export default function RepoIssuesPage() {
  const params = useParams<{ owner: string; repo: string }>();
  const owner = decodeURIComponent(params.owner);
  const name = decodeURIComponent(params.repo);
  const { dashboard, error, loading } = useWorkspace();
  const [showDismissed, setShowDismissed] = useState(false);

  if (loading || !dashboard) {
    return (
      <div className="page-body">
        <p className="muted">{error || "Loading…"}</p>
      </div>
    );
  }
  const rv = findRepo(dashboard, owner, name);
  if (!rv) {
    return (
      <>
        <header className="page-bar">
          <nav className="crumbs">
            <Link href="/app">Overview</Link>
          </nav>
          <h1>Repository not found</h1>
        </header>
        <div className="page-body">
          <p className="muted">That repository is not in this workspace.</p>
        </div>
      </>
    );
  }

  const findings = repoFindings(dashboard, rv.repository.id);
  const dismissed = findings.filter((f) => f.status === "ignored");
  const groups = ISSUE_GROUPS.map((g) => ({
    ...g,
    rows: findings
      .filter((f) => f.status === g.status)
      .sort(
        (a, b) =>
          Number(b.est_monthly_savings_usd || 0) -
          Number(a.est_monthly_savings_usd || 0),
      ),
  })).filter((g) => g.rows.length);

  return (
    <>
      <RepoHeader dash={dashboard} rv={rv} tab="issues" />
      <div className="page-body">
        {!groups.length &&
        !(showDismissed && dismissed.length) &&
        !rv.validation_checks?.length ? (
          <div className="card empty-state">
            {rv.repository.backfill_status === "scanning" ? (
              <>
                <h2>
                  <Loader2 size={18} className="spin-icon" aria-hidden="true" />
                  Scanning workflows…
                </h2>
                <p>
                  TrimCI is reading workflow files and recent Actions runs from{" "}
                  <strong>{rv.repository.full_name}</strong>. Findings will
                  appear here automatically in a moment.
                </p>
              </>
            ) : rv.workflow_count === 0 ? (
              <>
                <h2>No Actions workflows found</h2>
                <p>
                  TrimCI found no YAML files in <code>.github/workflows</code>{" "}
                  on <strong>{rv.repository.default_branch}</strong>. Paste a
                  workflow from another branch.
                </p>
                <Link href="/audit" className="btn btn-primary">
                  Review a workflow
                </Link>
              </>
            ) : (
              <>
                <h2>No open patches</h2>
                <p>
                  No automated workflow patch is pending for this repository.
                </p>
              </>
            )}
          </div>
        ) : groups.length ? (
          <div className="card issue-list">
            {groups.map((g) => (
              <div key={g.key}>
                <div className="group-head">
                  <span
                    className={`status-dot status-${g.status}`}
                    aria-hidden="true"
                  />
                  <h2>{g.title}</h2>
                  <span className="group-count">{g.rows.length}</span>
                </div>
                {g.rows.map((f) => {
                  const impact = findingImpact(f, rv.repository.is_private);
                  const primaryCat = impact.categories[0]?.key || "time";
                  return (
                    <Link
                      key={f.id}
                      className="issue-row"
                      href={repoHref(
                        rv.repository.full_name,
                        `/issues/${encodeURIComponent(f.id)}`,
                      )}
                    >
                      <span
                        className={`status-dot status-${f.status}`}
                        aria-hidden="true"
                      />
                      <div>
                        <div className="issue-title">{displayTitle(f)}</div>
                        <div className="issue-file">
                          {workflowFile(f.workflow_path)}
                          {f.job_id ? ` · ${f.job_id}` : ""}
                        </div>
                      </div>
                      <div className="issue-impact-col">
                        {impact.isPriced ? (
                          <span className="issue-save">{impact.rowBadge}</span>
                        ) : (
                          <span
                            className={`impact-pill impact-${primaryCat} is-compact`}
                          >
                            {impact.rowBadge}
                          </span>
                        )}
                      </div>
                    </Link>
                  );
                })}
              </div>
            ))}
          </div>
        ) : null}

        {dismissed.length ? (
          <p style={{ marginTop: 12 }}>
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => setShowDismissed((v) => !v)}
            >
              {showDismissed ? "Hide dismissed" : "Show dismissed"}
            </button>
          </p>
        ) : null}

        {showDismissed && dismissed.length ? (
          <div className="card issue-list" style={{ marginTop: 12 }}>
            <div className="group-head">
              <span className="status-dot status-ignored" aria-hidden="true" />
              <h2>Dismissed</h2>
              <span className="group-count">{dismissed.length}</span>
            </div>
            {dismissed.map((f) => {
              const impact = findingImpact(f, rv.repository.is_private);
              return (
                <Link
                  key={f.id}
                  className="issue-row"
                  href={repoHref(
                    rv.repository.full_name,
                    `/issues/${encodeURIComponent(f.id)}`,
                  )}
                >
                  <span
                    className="status-dot status-ignored"
                    aria-hidden="true"
                  />
                  <div>
                    <div className="issue-title">{displayTitle(f)}</div>
                    <div className="issue-file">
                      {workflowFile(f.workflow_path)}
                      {f.job_id ? ` · ${f.job_id}` : ""}
                    </div>
                  </div>
                  <div className="issue-save is-zero">{impact.rowBadge}</div>
                </Link>
              );
            })}
          </div>
        ) : null}

        <WorkflowChecks
          checks={rv.validation_checks}
          stacks={rv.detected_stacks}
          repository={rv.repository}
        />
      </div>
    </>
  );
}
