"use client";

import { useEffect, useRef, useState } from "react";
import { api } from "@/lib/api";
import { money } from "@/lib/format";

type Billing = {
  from: string;
  to: string;
  actual: number;
  matched_days: number;
  imported_days: number;
  windows?: { number: number; merge_day: string; matched_days: number; before?: number; after?: number }[];
};

export function BilledSavings({ repo, canImport }: { repo: number; canImport: boolean }) {
  const path = `/api/v1/investigation/billing?repo_id=${repo}`;
  const [billing, setBilling] = useState<Billing | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(true);
  const request = useRef<AbortController | null>(null);

  useEffect(() => {
    const controller = new AbortController();
    request.current = controller;
    api<{ billing: Billing | null }>(path, { signal: controller.signal })
      .then(data => setBilling(data.billing))
      .catch(() => { if (!controller.signal.aborted) setError("Billing data unavailable."); })
      .finally(() => { if (!controller.signal.aborted) setBusy(false); });
    return () => controller.abort();
  }, [path]);

  async function upload(file: File) {
    setBusy(true);
    setError("");
    try {
      if (file.size > 4 * 1024 * 1024) throw new Error("Choose a usage report up to 4 MiB.");
      const data = await api<{ billing: Billing }>(path, {
        method: "POST", body: await file.text(), signal: request.current?.signal,
      });
      setBilling(data.billing);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "Import failed.");
    } finally {
      setBusy(false);
    }
  }

  return <section className="card">
    <h2>GitHub Actions billing</h2>
    {canImport && <label>Replace the current comparison with a GitHub usage JSON report
      <input type="file" accept=".json,application/json" disabled={busy} onChange={event => {
        const file = event.target.files?.[0];
        if (file) void upload(file);
        event.target.value = "";
      }} />
    </label>}
    {error && <p role="alert">{error}</p>}
    {busy ? <p role="status">Checking billing data…</p> : billing ? <>
      <p>{money(billing.actual)} in net charges across {billing.matched_days} of {billing.imported_days} imported days with matching job data, {billing.from} to {billing.to}.</p>
      <p>Each comparison covers 14 full UTC days on either side of a merge, excluding merge day. Other workloads affect repository charges. Overlapping comparisons cannot be added together.</p>
      {billing.windows?.map(row => <p key={row.number}>
        <b>#{row.number} · {row.merge_day}</b>{" "}
        {row.before === undefined || row.after === undefined
          ? `${row.matched_days} of 28 days matched. Comparison unavailable.`
          : `${money(row.before)} before, ${money(row.after)} after. ${money(Math.abs(row.before - row.after))} ${row.after > row.before ? "increase" : row.after < row.before ? "decrease" : "change"}.`}
      </p>)}
    </> : <p>No billing report imported.</p>}
  </section>;
}
