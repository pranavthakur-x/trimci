"use client";

import Link from "next/link";
import { useParams } from "next/navigation";
import { useState } from "react";
import { RepoHeader } from "@/components/RepoHeader";
import { useWorkspace } from "@/components/WorkspaceProvider";
import { ISSUE_GROUPS } from "@/lib/copy";
import { displayTitle, findRepo, money, repoFindings, repoHref, workflowFile } from "@/lib/format";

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
      .sort((a, b) => Number(b.est_monthly_savings_usd || 0) - Number(a.est_monthly_savings_usd || 0)),
  })).filter((g) => g.rows.length);

  return (
    <>
      <RepoHeader dash={dashboard} rv={rv} tab="issues" />
      <div className="page-body">
        {!groups.length && !(showDismissed && dismissed.length) ? (
          <div className="card empty-state">
            {rv.workflow_count === 0 ? (
              <>
                <h2>No Actions workflows found</h2>
                <p>
                  TrimCI found no YAML files in <code>.github/workflows</code> on{" "}
                  <strong>{rv.repository.default_branch}</strong>. Try an example or paste a workflow from
                  another branch.
                </p>
                <Link href="/audit" className="btn btn-primary">
                  Review a workflow
                </Link>
              </>
            ) : (
              <>
                <h2>No findings to show</h2>
                <p>No verified change is available in this view. Some rules need more run history.</p>
              </>
            )}
          </div>
        ) : (
          <div className="card issue-list">
            {groups.map((g) => (
              <div key={g.key}>
                <div className="group-head">
                  <span className={`status-dot status-${g.status}`} aria-hidden="true" />
                  <h2>{g.title}</h2>
                  <span className="group-count">{g.rows.length}</span>
                </div>
                {g.rows.map((f) => (
                  <Link
                    key={f.id}
                    className="issue-row"
                    href={repoHref(rv.repository.full_name, `/issues/${encodeURIComponent(f.id)}`)}
                  >
                    <span className={`status-dot status-${f.status}`} aria-hidden="true" />
                    <div>
                      <div className="issue-title">{displayTitle(f)}</div>
                      <div className="issue-file">{workflowFile(f.workflow_path)}</div>
                    </div>
                    <div
                      className={`issue-save${Number(f.est_monthly_savings_usd || 0) === 0 ? " is-zero" : ""}`}
                    >
                      {f.est_monthly_savings_usd > 0
                        ? money(f.est_monthly_savings_usd) + "/mo"
                        : f.est_monthly_mins_saved > 0
                          ? f.est_monthly_mins_saved + " min/mo"
                          : "Unpriced"}
                    </div>
                  </Link>
                ))}
              </div>
            ))}
          </div>
        )}
        {dismissed.length ? (
          <p style={{ marginTop: 12 }}>
            <button type="button" className="btn btn-sm" onClick={() => setShowDismissed((v) => !v)}>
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
            {dismissed.map((f) => (
              <Link
                key={f.id}
                className="issue-row"
                href={repoHref(rv.repository.full_name, `/issues/${encodeURIComponent(f.id)}`)}
              >
                <span className="status-dot status-ignored" aria-hidden="true" />
                <div>
                  <div className="issue-title">{displayTitle(f)}</div>
                  <div className="issue-file">{workflowFile(f.workflow_path)}</div>
                </div>
                <div className="issue-save">
                  {f.est_monthly_savings_usd > 0
                    ? money(f.est_monthly_savings_usd) + "/mo"
                    : f.est_monthly_mins_saved > 0
                      ? f.est_monthly_mins_saved + " min/mo"
                      : "Unpriced"}
                </div>
              </Link>
            ))}
          </div>
        ) : null}
      </div>
    </>
  );
}
