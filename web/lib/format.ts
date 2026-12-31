import {
  IMPACT_LABELS,
  RULE_IMPACT,
  RULE_SUMMARIES,
  RULE_TITLES,
  type ImpactCategory,
} from "./copy";
import type { Dashboard, Finding, RepoView } from "./types";

export function money(n: number) {
  return "$" + Number(n || 0).toFixed(2);
}

export function money3(n: number) {
  return "$" + Number(n || 0).toFixed(3);
}

export function splitRepo(fullName: string) {
  const parts = String(fullName || "").split("/");
  if (parts.length < 2) return { owner: "", name: fullName || "" };
  return { owner: parts[0], name: parts.slice(1).join("/") };
}

export function repoHref(fullName: string, suffix = "") {
  const { owner, name } = splitRepo(fullName);
  return `/repos/${encodeURIComponent(owner)}/${encodeURIComponent(name)}${suffix}`;
}

export function workflowFile(path: string) {
  const parts = String(path || "").split("/");
  return parts[parts.length - 1] || path;
}

export function displayTitle(f: Finding) {
  return RULE_TITLES[f.rule_id] || String(f.title || "").replace(/`/g, "");
}

export function issueSummary(f: Finding) {
  if (RULE_SUMMARIES[f.rule_id]) return RULE_SUMMARIES[f.rule_id];
  return String(f.rationale || "").replace(/`/g, "");
}

export type FindingImpactView = {
  categories: { key: ImpactCategory; label: string }[];
  headline: string;
  subline: string;
  rowBadge: string;
  isPriced: boolean;
  timeMetric: string;
  timeNote: string;
  moneyMetric: string;
  moneyNote: string;
  cacheMetric: string;
  cacheNote: string;
  standard: string;
  validationSteps: string[];
};

export function findingImpact(
  f: Finding,
  isPrivate?: boolean,
): FindingImpactView {
  const meta = RULE_IMPACT[f.rule_id];
  const usd = Number(f.est_monthly_savings_usd || 0);
  const mins = Number(f.est_monthly_mins_saved || 0);
  const latency = Number(f.est_pr_latency_saved_sec || 0);
  const sampled = Number(f.evidence?.sampled_runs_count || 0);
  const obsDays = Number(f.evidence?.observation_days || 0);
  const estimateBasis = sampled
    ? `Estimated from ${sampled} samples${obsDays ? ` over ${obsDays} days` : ""}.`
    : "Estimate only. Validate against completed runs.";
  const publicFree = isPrivate === false && usd === 0;

  let rawCats: ImpactCategory[] = meta ? [...meta.categories] : ["time"];
  if (publicFree) {
    // Do not display a misleading "Saves money" badge on public repos where standard GitHub runners are free ($0/min).
    rawCats = rawCats.filter((c) => c !== "money");
    if (rawCats.length === 0) rawCats = ["time"];
  }
  if (usd > 0 && !rawCats.includes("money")) rawCats.unshift("money");
  if ((mins > 0 || latency > 0) && !rawCats.includes("time"))
    rawCats.push("time");
  const categories = rawCats.map((key) => ({
    key,
    label: IMPACT_LABELS[key],
  }));

  // 1. Accurate Time metric
  let timeMetric = meta?.timeFallbackValue || "Needs run history";
  let timeNote =
    meta?.timeFallbackNote ||
    "Measures exact minutes saved once CI runs are observed.";
  if (mins > 0 && latency > 0) {
    timeMetric = `${Math.round(mins).toLocaleString()} min/mo · ~${Math.round(latency)}s/PR`;
    timeNote = estimateBasis;
  } else if (mins > 0) {
    timeMetric = `${Math.round(mins).toLocaleString()} min / month`;
    timeNote = estimateBasis;
  } else if (latency > 0) {
    timeMetric = `~${Math.round(latency)}s faster / PR`;
    timeNote = estimateBasis;
  }

  // 2. Accurate Money metric
  let moneyMetric = "Not yet measured";
  let moneyNote =
    "Check runner type, included minutes and completed runs before estimating cost.";
  if (usd > 0) {
    moneyMetric = `${money(usd)} / month`;
    moneyNote =
      sampled > 0
        ? estimateBasis
        : "Estimated from workflow runner pricing and scenario volume.";
  } else if (publicFree) {
    moneyMetric = "Standard compute is free";
    moneyNote =
      "Public repositories pay no standard runner fees. Larger runners can incur charges.";
  }

  // 3. Cache / Storage / Risk metric
  const cacheMetric = meta?.cacheOrRiskValue || "Workflow hygiene";
  const cacheNote =
    meta?.cacheOrRiskNote || "Improves CI reliability without changing cache.";

  const standard = meta?.standard || "GitHub Actions Best Practice";
  const validationSteps = meta?.validationSteps || [
    "Review the generated YAML diff and verify required status checks still pass on a pull request.",
  ];

  const headline =
    usd > 0
      ? `Estimated savings of ${money(usd)}/mo`
      : mins > 0
        ? `Saves ~${Math.round(mins).toLocaleString()} runner min/mo`
        : latency > 0
          ? `~${Math.round(latency)}s faster per pull request`
          : meta?.headline || "Improves CI efficiency & reliability";

  const overlaps = f.evidence?.replay?.overlaps;
  const rowBadge = overlaps
    ? `${overlaps} overlapping ${overlaps === 1 ? "run" : "runs"}`
    : usd > 0
      ? `~${money(usd)}/mo`
      : mins > 0
        ? `~${Math.round(mins)} min/mo`
        : latency > 0
          ? `~${Math.round(latency)}s faster`
          : meta?.shortLabel || "Efficiency fix";

  return {
    categories,
    headline,
    subline: meta?.detail || issueSummary(f),
    rowBadge,
    isPriced: usd > 0 || mins > 0 || latency > 0,
    timeMetric,
    timeNote,
    moneyMetric,
    moneyNote,
    cacheMetric,
    cacheNote,
    standard,
    validationSteps,
  };
}

export function repoFindings(dash: Dashboard, repoID: number) {
  return (dash.findings || []).filter((f) => f.repo_id === repoID);
}

export function openIssueCount(dash: Dashboard, repoID: number) {
  return repoFindings(dash, repoID).filter((f) => f.status === "open").length;
}

export function possibleSavings(dash: Dashboard, repoID: number) {
  return repoFindings(dash, repoID)
    .filter((f) => f.status === "open" || f.status === "pr_created")
    .reduce((sum, f) => sum + Number(f.est_monthly_savings_usd || 0), 0);
}

export function confirmedSavings(dash: Dashboard, repoID: number) {
  return (dash.realized_savings || [])
    .filter((rs) => rs.repo_id === repoID)
    .reduce((sum, rs) => sum + Number(rs.realized_monthly_usd || 0), 0);
}

export function topIssue(dash: Dashboard, repoID: number) {
  return (
    repoFindings(dash, repoID)
      .filter((f) => f.status === "open")
      .sort(
        (a, b) =>
          Number(b.est_monthly_savings_usd || 0) -
          Number(a.est_monthly_savings_usd || 0),
      )[0] || null
  );
}

export function findRepo(dash: Dashboard, owner: string, name: string) {
  const full = `${owner}/${name}`;
  return (
    (dash.repositories || []).find((rv) => rv.repository.full_name === full) ||
    null
  );
}

export function statusTitle(status: string) {
  if (status === "ignored") return "Dismissed";
  if (status === "open") return "To do";
  if (status === "pr_created") return "In progress";
  if (status === "snoozed") return "Later";
  if (status === "resolved") return "Done";
  return status;
}

export function repoInitial(name: string) {
  const ch = String(name || "")
    .trim()
    .charAt(0);
  return ch ? ch.toUpperCase() : "?";
}

export function rewriteRegression(text: string) {
  const raw = String(text || "");
  if (raw.includes("concurrency") && raw.toLowerCase().includes("cancel")) {
    return "This pull request removes automatic cancellation of outdated runs, so older commits can keep using CI minutes.";
  }
  if (raw.includes("paths") && raw.includes("pull_request")) {
    return "This pull request removes the path filter, so documentation-only changes will run the full workflow.";
  }
  const rate = /increased from `?\$([0-9.]+)`? to `?\$([0-9.]+)`?/.exec(raw);
  if (rate) {
    return `The estimated cost per run increased from $${rate[1]} to $${rate[2]}.`;
  }
  return raw.replace(/`/g, "");
}

export function cacheSentence(rv: RepoView) {
  const used = Number(rv.cache_active_gb || 0).toFixed(1);
  if (rv.near_ten_gb_cliff) {
    return `This repository is using ${used} GB of cache. Check your repository’s configured limit and review old entries.`;
  }
  return `This repository is using ${used} GB of cache. GitHub repository settings can change the storage limit.`;
}
