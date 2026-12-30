export type FindingStatus = "open" | "pr_created" | "snoozed" | "resolved" | "ignored" | string;

export type Repository = {
  id: number;
  full_name: string;
  default_branch: string;
  is_private: boolean;
  is_enabled: boolean;
};

export type RepoView = {
  repository: Repository;
  cache_active_gb: number;
  cache_usage_pct: number;
  cache_entry_count: number;
  near_ten_gb_cliff: boolean;
  is_sample: boolean;
};

export type Finding = {
  id: string;
  repo_id: number;
  workflow_path: string;
  job_id?: string;
  rule_id: string;
  status: FindingStatus;
  confidence: string;
  est_monthly_savings_usd: number;
  est_monthly_mins_saved: number;
  est_pr_latency_saved_sec: number;
  title: string;
  rationale: string;
  unified_diff_preview?: string;
};

export type OptimizationPR = {
  id: string;
  finding_id: string;
  github_pr_number: number;
  state: string;
  benchmark_status: string;
};

export type RealizedSavings = {
  id: string;
  pr_id: string;
  repo_id: number;
  baseline_cost_per_run: number;
  post_merge_cost_per_run: number;
  post_merge_runs_count: number;
  realized_monthly_usd: number;
};

export type Dashboard = {
  realized_monthly_usd: number;
  pending_monthly_usd: number;
  pending_mins_saved: number;
  repo_count: number;
  repositories: RepoView[];
  findings: Finding[];
  prs: OptimizationPR[];
  realized_savings: RealizedSavings[];
  probe_snippet_yaml: string;
};

export type Session = {
  oauth_required: boolean;
  signed_in: boolean;
  login: string;
  orgs: string[] | null;
  billing_configured: boolean;
};

export type AnalyzeResult = {
  findings: Finding[];
  secret_warnings?: unknown[];
};

export type CompareResult = {
  has_cost_increase: boolean;
  monthly_delta_usd: number;
  regressions?: string[];
};

export type ApiError = {
  message?: string;
};
