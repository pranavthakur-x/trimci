"use client";

import { useState } from "react";
import { api } from "@/lib/api";

type Review = { path: string; base: string; diff: string; digest: string; expires: number };

export function DraftApproval({ repo, finding, rollback }: { repo: number } & ({ finding: string; rollback?: never } | { finding?: never; rollback: number })) {
  const [review, setReview] = useState<Review>();
  const [number, setNumber] = useState<number>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const path = rollback !== undefined ? `/api/v2/repositories/${repo}/pulls/${rollback}/rollback` : `/api/v2/repositories/${repo}/findings/${encodeURIComponent(finding)}/draft`;
  async function submit() {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      if (!review) {
        setReview(await api<Review>(path, { method: "POST", body: "{}" }));
      } else {
        const created = await api<{ number: number }>(path, { method: "POST", body: JSON.stringify({ approve: review.digest, expires: review.expires }) });
        setNumber(created.number);
        setReview(undefined);
      }
    } catch (cause) {
      setReview(undefined);
      setError(cause instanceof Error ? cause.message : "Draft unavailable.");
    } finally {
      setBusy(false);
    }
  }

  return <section className="card validation-guide-card">
    <h2>{rollback ? `Review reversal of #${rollback}` : "Draft pull request"}</h2>
    {error && <p role="alert">{error}</p>}
    {number ? <p role="status">Draft #{number} created.</p> : <>
      {review ? <>
        <p>Review {review.path} at <code>{review.base}</code>. Review expires at {new Date(review.expires * 1000).toLocaleTimeString()}. Approval creates a branch, signed commit and draft pull request on GitHub.</p>
        <pre style={{ overflowX: "auto" }}>{review.diff}</pre>
        <button disabled={busy} onClick={() => setReview(undefined)}>Cancel</button>
      </> : <p>Check the current GitHub revision and repository policy before approving a change.</p>}
      <button className="btn btn-primary" disabled={busy} onClick={submit}>
        {busy ? "Working…" : review ? "Approve and create draft PR" : "Check draft eligibility"}
      </button>
    </>}
  </section>;
}
