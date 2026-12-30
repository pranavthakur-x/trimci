"use client";

import { useState } from "react";
import { GitCompare } from "lucide-react";
import { AnimatePresence, motion } from "motion/react";
import { api } from "@/lib/api";
import { COMPARE_AFTER, COMPARE_BEFORE } from "@/lib/copy";
import { money, rewriteRegression } from "@/lib/format";
import type { CompareResult } from "@/lib/types";

export default function ComparePage() {
  const [before, setBefore] = useState(COMPARE_BEFORE);
  const [after, setAfter] = useState(COMPARE_AFTER);
  const [result, setResult] = useState<CompareResult | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  async function compare() {
    setBusy(true);
    setError("");
    try {
      const data = await api<CompareResult>("/api/v1/firewall/evaluate", {
        method: "POST",
        body: JSON.stringify({ before_yaml: before, after_yaml: after, monthly_runs: 200 }),
      });
      setResult(data);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not compare these workflows");
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <header className="page-bar">
        <div className="page-bar-row">
          <div>
            <h1>Compare a pull request</h1>
            <p className="summary">Compare the workflow on main with the version in the pull request.</p>
          </div>
          <button type="button" className="btn btn-primary" disabled={busy} onClick={() => void compare()}>
            <GitCompare size={15} aria-hidden="true" />
            {busy ? "Comparing…" : "Compare"}
          </button>
        </div>
      </header>
      <div className="page-body">
        {error ? <p className="danger-text">{error}</p> : null}
        <AnimatePresence mode="wait">
          {result ? (
            <motion.div
              key={result.has_cost_increase ? "bad" : "ok"}
              className={`notice${result.has_cost_increase ? " is-bad" : ""}`}
              initial={{ opacity: 0, y: -8 }}
              animate={{ opacity: 1, y: 0 }}
              exit={{ opacity: 0, y: -6 }}
              transition={{ duration: 0.24 }}
            >
              {result.has_cost_increase ? (
                <>
                  <p>This pull request would cost <strong>{money(result.monthly_delta_usd)}</strong> more per month.</p>
                  <div className="compare-bars" aria-hidden="true">
                    <div className="compare-bar-row">
                      <span>main</span>
                      <div className="compare-track"><motion.i initial={{ width: 0 }} animate={{ width: "32%" }} transition={{ duration: 0.45 }} /></div>
                    </div>
                    <div className="compare-bar-row is-hot">
                      <span>PR</span>
                      <div className="compare-track"><motion.i initial={{ width: 0 }} animate={{ width: "88%" }} transition={{ duration: 0.55, delay: 0.08 }} /></div>
                    </div>
                  </div>
                  <ul className="compare-list">
                    {(result.regressions || []).map((item) => <li key={item}>{rewriteRegression(item)}</li>)}
                  </ul>
                </>
              ) : (
                <p>This pull request does not raise monthly CI cost.</p>
              )}
            </motion.div>
          ) : null}
        </AnimatePresence>
        <div className="tool-grid">
          <div className="card panel tool-col">
            <label className="panel-head" htmlFor="compare-before">main</label>
            <textarea id="compare-before" className="editor" spellCheck={false} value={before} onChange={(e) => setBefore(e.target.value)} />
          </div>
          <div className="card panel tool-col">
            <label className="panel-head" htmlFor="compare-after">pull request</label>
            <textarea id="compare-after" className="editor" spellCheck={false} value={after} onChange={(e) => setAfter(e.target.value)} />
          </div>
        </div>
      </div>
    </>
  );
}
