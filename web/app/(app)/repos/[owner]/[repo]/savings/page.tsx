"use client";

import Link from "next/link";
import { useParams } from "next/navigation";
import { motion } from "motion/react";
import { NumberTicker } from "@/components/MotionPrimitives";
import { RepoHeader } from "@/components/RepoHeader";
import { BilledSavings } from "@/components/BilledSavings";
import { DraftApproval } from "@/components/DraftApproval";
import { useWorkspace } from "@/components/WorkspaceProvider";
import { findRepo, money, money3 } from "@/lib/format";

export default function RepoSavingsPage() {
  const params = useParams<{ owner: string; repo: string }>();
  const { dashboard, error, loading, session } = useWorkspace();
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
  const rows = (dashboard.realized_savings || []).filter((rs) => rs.repo_id === rv.repository.id);
  const total = rows.reduce((sum, rs) => sum + Number(rs.realized_monthly_usd || 0), 0);
  return (
    <>
      <RepoHeader dash={dashboard} rv={rv} tab="savings" />
      <div className="page-body">
        <BilledSavings key={rv.repository.id} repo={rv.repository.id} canImport={session.workspace?.role === "owner" || session.workspace?.role === "admin"} />
        {!rows.length ? (
          <div className="card empty-state">
            <h2>No post-merge observations yet</h2>
            <p>
              TrimCI compares successful runs of the same workflow over the 14 days before and after a merge.
              Both windows need job data.
            </p>
          </div>
        ) : (
          <div className="card">
            <p>Signed gross projections from before and after the merge. Negative values indicate higher costs. Billing and causality are unverified.</p>
            {rows.some(row => row.post_merge_cost_per_run > row.baseline_cost_per_run) && <p role="alert">A workflow became more expensive per run. Further drafts for that workflow are blocked pending review.</p>}
            {session.workspace?.role === "owner" && rows.filter(row => row.post_merge_cost_per_run > row.baseline_cost_per_run).map(row => {
              const pr = dashboard.prs.find(item => item.id === row.pr_id && item.repo_id === rv.repository.id);
              return pr ? <DraftApproval key={pr.id} repo={rv.repository.id} rollback={pr.github_pr_number} /> : null;
            })}
            <table className="data-table">
              <thead>
                <tr>
                  <th>Before</th>
                  <th>After</th>
                  <th>Runs</th>
                  <th className="col-num">Projected monthly change</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((rs) => {
                  const scale = Math.max(rs.baseline_cost_per_run, rs.post_merge_cost_per_run, 0.000001);
                  const afterPct = (rs.post_merge_cost_per_run / scale) * 100;
                  return (
                    <tr key={rs.id}>
                      <td className="money">
                        <div>{money3(rs.baseline_cost_per_run)} / run</div>
                        <div className="mini-delta-track">
                          <span style={{ width: (rs.baseline_cost_per_run / scale) * 100 + "%" }} />
                        </div>
                      </td>
                      <td className="money">
                        <div>{money3(rs.post_merge_cost_per_run)} / run</div>
                        <div className="mini-delta-track">
                          <motion.span
                            className={rs.post_merge_cost_per_run < rs.baseline_cost_per_run ? "is-save" : ""}
                            initial={{ width: "100%" }}
                            animate={{ width: `${afterPct}%` }}
                            transition={{ duration: 0.65, ease: [0.16, 1, 0.3, 1] }}
                          />
                        </div>
                      </td>
                      <td>{rs.post_merge_runs_count}</td>
                      <td className="col-num money">
                        <NumberTicker
                          value={Number(rs.realized_monthly_usd || 0)}
                          prefix="$"
                          suffix=" / month"
                          decimals={2}
                        />
                      </td>
                    </tr>
                  );
                })}
              </tbody>
              <tfoot>
                <tr>
                  <td colSpan={3}>Total</td>
                  <td className="col-num money">{money(total)} / month</td>
                </tr>
              </tfoot>
            </table>
          </div>
        )}
        <p className="muted" style={{ marginTop: 12 }}>
          <Link href="/app">Back to overview</Link>
        </p>
      </div>
    </>
  );
}
