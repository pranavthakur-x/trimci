"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { ArrowRightLeft, GitCompareArrows, RotateCcw } from "lucide-react";
import {
  exampleScenario,
  ProjectionDetails,
  ScenarioFields,
  WorkflowEditor,
} from "@/components/WorkflowTools";
import { api } from "@/lib/api";
import { COMPARE_AFTER, COMPARE_BEFORE } from "@/lib/copy";
import { money } from "@/lib/format";
import type { CompareResult, Scenario } from "@/lib/types";

const defaults = { ...exampleScenario, monthly_runs: 200 };

export default function ComparePage() {
  const [before, setBefore] = useState(COMPARE_BEFORE);
  const [after, setAfter] = useState(COMPARE_AFTER);
  const [scenario, setScenario] = useState<Scenario>(defaults);
  const [result, setResult] = useState<CompareResult | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const request = useRef<AbortController | null>(null);
  const form = useRef<HTMLFormElement>(null);
  const max = Math.max(result?.before.monthly_usd || 0, result?.after.monthly_usd || 0, 0.001);
  const partial = result?.before.partial || result?.after.partial;
  const delta = result?.monthly_delta_usd || 0;

  const reset = useCallback(() => {
    request.current?.abort();
    setBusy(false);
    setResult(null);
    setError("");
  }, []);
  const compare = useCallback(
    async (original: string, proposed: string, options: Scenario) => {
      reset();
      const controller = new AbortController();
      request.current = controller;
      setBusy(true);
      try {
        const data = await api<CompareResult>("/api/v1/firewall/evaluate", {
          method: "POST",
          signal: controller.signal,
          body: JSON.stringify({ before_yaml: original, after_yaml: proposed, ...options }),
        });
        if (!controller.signal.aborted) setResult(data);
      } catch (e) {
        if (!controller.signal.aborted)
          setError(e instanceof Error ? e.message : "Could not compare these workflows");
      } finally {
        if (!controller.signal.aborted) setBusy(false);
      }
    },
    [reset],
  );
  const loadExample = useCallback(() => {
    setBefore(COMPARE_BEFORE);
    setAfter(COMPARE_AFTER);
    setScenario(defaults);
    void compare(COMPARE_BEFORE, COMPARE_AFTER, defaults);
  }, [compare]);
  useEffect(() => {
    loadExample();
    return () => request.current?.abort();
  }, [loadExample]);
  return (
    <>
      <header className="page-bar">
        <div className="page-bar-row">
          <div>
            <h1>Compare workflows</h1>
            <p className="summary">Estimate the cost of a pull request before you merge it.</p>
          </div>
          <div className="actions">
            <button type="button" className="btn" onClick={loadExample}>
              <RotateCcw size={14} />
              Load example
            </button>
            <button
              type="button"
              className="btn"
              disabled={!before.trim()}
              onClick={() => {
                reset();
                setBefore(after);
                setAfter(before);
              }}
            >
              <ArrowRightLeft size={14} />
              Swap
            </button>
          </div>
        </div>
      </header>
      <div className="page-body">
        <form
          className="scenario-bar"
          ref={form}
          onSubmit={(e) => {
            e.preventDefault();
            if (!busy && after.trim()) void compare(before, after, scenario);
          }}
        >
          <ScenarioFields
            value={scenario}
            disabled={busy}
            onChange={(s) => {
              reset();
              setScenario(s);
            }}
          />
          <button className="btn btn-primary" disabled={busy || !after.trim()} type="submit">
            <GitCompareArrows size={16} />
            {busy ? "Comparing…" : "Compare"}
          </button>
        </form>
        {error ? (
          <div role="alert" className="review-warning compare-error">
            {error}
          </div>
        ) : null}
        {result && (
          <section className="card compare-report" aria-live="polite">
            <div>
              <h2 className={partial ? "warn-text" : delta > 0 ? "danger-text" : delta < 0 ? "decrease" : ""}>
                {partial
                  ? "Some jobs could not be priced"
                  : delta === 0
                    ? "No change in estimated runner cost"
                    : `${money(Math.abs(delta))} ${delta > 0 ? "more" : "less"} per month`}
              </h2>
              {!partial ? (
                <div className="comparison-bars">
                  {[result.before, result.after].map((value, i) => (
                    <div key={i}>
                      <span>{i ? "Proposed" : "Original"}</span>
                      <div>
                        <i
                          style={{ width: `${(value.monthly_usd / max) * 100}%` }}
                          className={i ? (delta > 0 ? "more" : "less") : ""}
                        />
                      </div>
                      <b>{money(value.monthly_usd)}</b>
                    </div>
                  ))}
                </div>
              ) : null}
            </div>
            <div>
              <h3>What to check</h3>
              {result.regressions?.length ? (
                <ul>
                  {result.regressions.map((r) => (
                    <li key={r}>{r}</li>
                  ))}
                </ul>
              ) : null}
              <p>
                Both versions use the same job duration and run count. Changes in trigger frequency, cache
                hits and plan allowances are excluded.
              </p>
            </div>
          </section>
        )}
        <div className="tool-grid compare-grid">
          <div>
            <article className="card">
              <WorkflowEditor
                label="Original workflow"
                value={before}
                onChange={(v) => {
                  reset();
                  setBefore(v);
                }}
                onRun={() => form.current?.requestSubmit()}
              />
            </article>
            {result ? <ProjectionDetails projection={result.before} label="Original estimate" /> : null}
            <p className="review-help">Leave the original empty to price a new workflow.</p>
          </div>
          <div>
            <article className="card">
              <WorkflowEditor
                label="Proposed workflow"
                value={after}
                onChange={(v) => {
                  reset();
                  setAfter(v);
                }}
                onRun={() => form.current?.requestSubmit()}
              />
            </article>
            {result ? <ProjectionDetails projection={result.after} label="Proposed estimate" /> : null}
          </div>
        </div>
      </div>
    </>
  );
}
