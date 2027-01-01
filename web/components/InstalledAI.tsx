"use client";

import { useEffect, useState } from "react";
import { ExperimentSchedule } from "./ExperimentSchedule";
import { api } from "@/lib/api";

type Policy = {
  owner: boolean;
  configured: boolean;
  enabled: boolean;
  selected: boolean;
  status?: string;
  probe?: { hypothesis: string; alternative: string; measurement: string };
  sample?: { duration_seconds: number };
  assessment?: string;
  protocol?: { probe: string; endpoint: string; intervention: string; control: string };
};

export function InstalledAI({ query }: { query: string }) {
  const path = "/api/v1/investigation/evidence/ai?" + query;
  const [policy, setPolicy] = useState<Policy>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    api<Policy>(path, { signal: controller.signal, cache: "no-store" })
      .then(setPolicy)
      .catch(() => { if (!controller.signal.aborted) setError("Could not load AI settings."); });
    return () => controller.abort();
  }, [path]);

  async function update(enable: boolean) {
    setBusy(true);
    setError("");
    try {
      setPolicy(await api<Policy>(path, { method: "POST", body: JSON.stringify({ enable }) }));
    } catch (e) {
      setError(e instanceof Error ? e.message : "Could not save policy.");
    } finally {
      setBusy(false);
    }
  }
  return <section aria-live="polite">
    <h3>Automatic investigation</h3>
    {error && <p role="alert">{error}</p>}
    {policy && <>
      <p>{policy.selected ? "Enabled for this workflow and goal." : policy.enabled ? "Enabled for another workflow or goal in this repository." : "Off for this repository."}
        {!policy.configured && " Requires a configured model, queue and evidence collector."}</p>
      {policy.owner && <>
        <small>Future trusted runs can send anonymous timing summaries and workflow counts to the configured model. At most one credit per repository per UTC day. A new selection replaces the previous one.</small>
        <div>
          {!policy.selected && policy.configured && <button disabled={busy} onClick={() => update(true)}>Enable for this workflow and goal</button>}
          {policy.enabled && <button disabled={busy} onClick={() => update(false)}>Disable for repository</button>}
        </div>
      </>}
      {policy.status && <p>Current evidence · {policy.status}</p>}
      {policy.probe && <>
        <p><b>Hypothesis</b> {policy.probe.hypothesis} ({policy.sample?.duration_seconds} s observed)</p>
        <p><b>Alternative</b> {policy.probe.alternative}</p>
        <p>{policy.probe.measurement}</p>
        {policy.assessment && <p>{policy.assessment}</p>}
        {policy.protocol && <details><summary>Experiment proposal</summary>
            <p>Probe <code>{policy.protocol.probe}</code></p>
            <ExperimentSchedule probe={policy.protocol.probe} />
          <p>{policy.protocol.endpoint}</p><p>{policy.protocol.intervention}</p><p>{policy.protocol.control}</p>
        </details>}
      </>}
    </>}
  </section>;
}
