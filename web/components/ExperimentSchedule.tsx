"use client";

import { useState } from "react";

export function ExperimentSchedule({ probe }: { probe: string }) {
  const [ids, setIds] = useState("");
  const [margin, setMargin] = useState("");
  const [loss, setLoss] = useState("");
  const [cap, setCap] = useState("");
  const [timeout, setTimeoutSeconds] = useState("");
  const workloads = ids.trim() ? ids.trim().split(/[\s,]+/) : [];
  const validIds = workloads.length >= 6 && workloads.length <= 1000 &&
    workloads.every(id => /^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$/.test(id)) &&
    new Set(workloads).size === workloads.length;
  const budget = 2 * workloads.length * Number(cap);
  const limit = probe === "failure" ? 1 : 1e12;
  const valid = validIds && Number(margin) > 0 && Number(margin) <= limit &&
    loss.trim() !== "" && Number(loss) >= 0 && Number(loss) <= limit &&
    Number.isSafeInteger(Number(cap)) && Number(cap) > 0 && Number.isSafeInteger(budget) &&
    Number.isInteger(Number(timeout)) && Number(timeout) > 0 && Number(timeout) <= 1800;

  function download() {
    if (!valid) return;
    const schedule = {
      probe, workloads, arm_cap_cents: Number(cap), timeout_seconds: Number(timeout),
      plan: { blocks: workloads.length, margin: Number(margin), tolerated_loss: Number(loss), cap_cents: budget },
    };
    const link = document.createElement("a");
    link.href = URL.createObjectURL(new Blob([JSON.stringify(schedule, null, 2)], { type: "application/json" }));
    link.download = "schedule.json";
    link.click();
    setTimeout(() => URL.revokeObjectURL(link.href), 1000);
  }

  return <details>
    <summary>Prepare a paired experiment</summary>
    <p>Enter 6–1,000 distinct independent workload IDs recognized by your trusted harness. Use letters, digits, dots, underscores or hyphens. Separate IDs with commas or spaces.</p>
    <div style={{ display: "grid", gap: 10 }}>
      <textarea aria-label="Workload IDs" value={ids} onChange={e => setIds(e.target.value)} maxLength={101000} />
      {ids && !validIds && <small>Check the workload count, ID format and duplicates.</small>}
      <label>Minimum gain ({probe === "failure" ? "fraction" : "seconds"}) <input type="number" step="any" value={margin} onChange={e => setMargin(e.target.value)} /></label>
      <label>Tolerable loss ({probe === "failure" ? "fraction" : "seconds"}) <input type="number" step="any" value={loss} onChange={e => setLoss(e.target.value)} /></label>
      <label>Maximum cents per arm <input type="number" min="1" value={cap} onChange={e => setCap(e.target.value)} /></label>
      <label>Timeout per arm (1–1,800 seconds) <input type="number" min="1" max="1800" value={timeout} onChange={e => setTimeoutSeconds(e.target.value)} /></label>
      {valid && <p>{workloads.length * 2} executions · {budget} cents maximum planned spend</p>}
      <button type="button" disabled={!valid} onClick={download}>Download schedule</button>
    </div>
    <p>Review locally with <code>trimci run-trial schedule.json /absolute/path/to/harness</code>. Downloading starts no jobs. Enforce spend limits in the harness.</p>
  </details>;
}
