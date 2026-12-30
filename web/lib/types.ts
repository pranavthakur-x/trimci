export type FindingStatus = "open" | "pr_created" | "snoozed" | "resolved" | "ignored" | string;

export type Repository = {
  id: number;
  installation_id?: number;
  full_name: string;
  default_branch: string;
  is_private: boolean;
  is_enabled: boolean;
  backfill_status?: string;
};

export type UsageDay = { date: string; job_count: number; minutes: number; cost: number };

export type RepoView = {
  workflow_count?: number;
  usage: UsageDay[] | null;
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
  evidence: {
    observation_days: number;
    sampled_runs_count: number;
    baseline_p50_seconds?: number;
    summary: string;
    evidence_run_ids?: number[];
  };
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
  github_app_configured?: boolean;
  github_app_slug?: string;
  github_install_url?: string;
  manifest_flow_enabled?: boolean;
  dev_login_enabled?: boolean;
  signed_in: boolean;
  login: string;
  avatar_url?: string;
  orgs: string[] | null;
  billing_configured: boolean;
  ai_configured: boolean;
};

export type GitHubInstallation = {
  id: number;
  account_id: number;
  account_login: string;
  account_type: string;
  avatar_url?: string;
};

export type GitHubSelectableRepo = {
  id: number;
  installation_id: number;
  full_name: string;
  owner: string;
  name: string;
  default_branch: string;
  is_private: boolean;
  checked: boolean;
  backfill_status?: string;
};

export type GitHubReposResponse = {
  connected: boolean;
  app_configured: boolean;
  app_slug: string;
  install_url: string;
  installations: GitHubInstallation[];
  repositories: GitHubSelectableRepo[];
};

export type GitHubManifestResponse = {
  already_configured: boolean;
  redirect_url?: string;
  action_url?: string;
  manifest?: string;
};

export type Scenario = { monthly_runs: number; minutes_per_job: number; public: boolean };
export type JobCost = {
  job: string;
  runner: string;
  rate: number;
  copies: number;
  monthly_usd: number;
  excluded?: string;
};
export type Projection = { jobs: JobCost[] | null; monthly_usd: number; partial: boolean };
export type ReviewNote = {
  job: string;
  step: number;
  line: number;
  title: string;
  reason: string;
  check: string;
};
export type AnalyzeResult = {
  findings: Finding[];
  patches?: Record<string, string>;
  projection: Projection;
  scenario: Scenario;
  diagnostics: string[] | null;
  secret_warnings: { kind: string; line: number }[] | null;
  withheld: number;
  ai_review?: { inspected: string[]; notes: ReviewNote[] };
  ai_notice?: string;
};

export type CompareResult = {
  has_cost_increase: boolean;
  monthly_delta_usd: number;
  regressions?: string[];
  before: Projection;
  after: Projection;
  scenario: Scenario;
};

export type ApiError = {
  message?: string;
};
