export type FindingStatus =
  "open" | "pr_created" | "snoozed" | "resolved" | "ignored" | string;

export type Repository = {
  id: number;
  installation_id?: number;
  full_name: string;
  default_branch: string;
  is_private: boolean;
  is_enabled: boolean;
  backfill_status?: string;
};

export type UsageDay = {
  date: string;
  job_count: number;
  minutes: number;
  cost: number;
  unknown_rate_jobs?: number;
};

export type SourceLocation = {
  path: string;
  job?: string;
  line?: number;
};

export type SharedDependency = {
  name: string;
  workflow: boolean;
  repos: number;
  versions: number;
  unpinned_repos: number;
  inheriting_repos: number;
  total: number;
  callers: (SourceLocation & {
    repo_id: number;
    ref: string;
    pinned: boolean;
    inherits?: boolean;
  })[];
};

export type ValidationCheck = {
  id: string;
  category: "security" | "release" | "quality" | "speed" | string;
  standard: string;
  title: string;
  status: "pass" | "missing" | "warn" | string;
  detail: string;
  verify?: string;
  locations?: SourceLocation[];
  count?: number;
  yaml_snippet?: string;
};

export type RepoView = {
  evidence_repo_id?: string;
  workflow_count?: number;
  usage: UsageDay[] | null;
  repository: Repository;
  cache_active_gb: number;
  cache_usage_pct: number;
  cache_entry_count: number;
  near_ten_gb_cliff: boolean;
  detected_stacks?: string[];
  validation_checks?: ValidationCheck[];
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
    replay?: ConcurrencyReplay;
    observation_days: number;
    sampled_runs_count: number;
    baseline_p50_seconds?: number;
    summary: string;
    evidence_run_ids?: number[];
  };
  unified_diff_preview?: string;
};

export type OptimizationPR = {
  repo_id: number;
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
  shared_dependencies?: SharedDependency[];
  realized_monthly_usd: number;
  pending_monthly_usd: number;
  pending_mins_saved: number;
  repo_count: number;
  repositories: RepoView[];
  findings: Finding[];
  prs: OptimizationPR[];
  realized_savings: RealizedSavings[];
};

export type Access = {
  id: string;
  name: string;
  role: "owner" | "admin" | "member" | "viewer";
  credits: number;
};

export type Session = {
  workspaces: Access[];
  workspace: Access | null;
  verified_email: boolean;
  credit_pack_size: number;
  github_configured?: boolean;
  github_app_configured?: boolean;
  github_app_login?: boolean;
  github_app_slug?: string;
  github_install_url?: string;
  signed_in: boolean;
  login: string;
  avatar_url?: string;
  orgs: string[] | null;
  billing_configured: boolean;
  ai_configured: boolean;
  ai_model?: string;
};

export type AISettings = {
  configured: boolean;
  model: string;
  reasoning_effort: string;
};

export type AITestResult = {
  ok: boolean;
  model: string;
  reply?: string;
  latency_ms: number;
  available_models?: string[];
  error?: string;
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

export type Scenario = {
  monthly_runs: number;
  minutes_per_job: number;
  public: boolean;
};
export type JobCost = {
  job: string;
  runner: string;
  rate: number;
  copies: number;
  monthly_usd: number;
  excluded?: string;
};
export type Projection = {
  jobs: JobCost[] | null;
  monthly_usd: number;
  partial: boolean;
};
export type ReviewNote = {
  job: string;
  step: number;
  line: number;
  title: string;
  reason: string;
  check: string;
};
export type AnalyzeResult = {
  detected_stacks?: string[];
  validation_checks?: ValidationCheck[];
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

export type ApiError = {
  message?: string;
};

export type StepProfile = {
  runs: number;
  jobs: number;
  from?: string;
  to?: string;
  steps: {
    workflow: string;
    job: string;
    event: string;
    runner: string;
    number: number;
    name: string;
    count: number;
    total_seconds: number;
    job_seconds: number;
    share: number;
    median_seconds?: number;
    samples: {
      run_id: number;
      job_id: number;
      at: string;
      seconds: number;
      job_seconds: number;
    }[];
  }[];
};

export type ConcurrencyReplay = {
  eligible_runs: number;
  history_checked?: boolean;
  overlaps: number;
  seconds: number;
  rounded_minutes?: number;
  review_reason?: string;
  pairs?: {
    pr: number;
    older_id: number;
    newer_id: number;
    created_at: string;
    replaced_at: string;
    completed_at: string;
    jobs: number;
    seconds: number;
    examples: {
      id: number;
      started_at: string;
      completed_at: string;
      seconds: number;
    }[];
  }[];
};
