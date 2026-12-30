"use client";

import Link from "next/link";
import { FormEvent, useCallback, useEffect, useMemo, useState } from "react";
import { useRouter } from "next/navigation";
import {
  ArrowRight,
  ArrowUpRight,
  Check,
  FolderGit2,
  GitBranch,
  Globe,
  Loader2,
  Lock,
  RefreshCw,
  Search,
  X,
} from "lucide-react";
import { GitHubMark } from "./Brand";
import { useWorkspace } from "./WorkspaceProvider";
import { api } from "@/lib/api";
import { repoHref } from "@/lib/format";
import { startGitHubConnect } from "@/lib/github-connect";
import type { Dashboard, GitHubReposResponse, GitHubSelectableRepo } from "@/lib/types";

export type RepoSelectorProps = {
  variant?: "inline" | "modal";
  headingId?: string;
  onClose?: () => void;
  onSaved?: () => void;
};

export function RepoSelector({ variant = "inline", headingId, onClose, onSaved }: RepoSelectorProps) {
  const router = useRouter();
  const { session, setDashboard, showToast } = useWorkspace();

  const [loadingRepos, setLoadingRepos] = useState(false);
  const [saving, setSaving] = useState(false);
  const [connecting, setConnecting] = useState(false);
  const [error, setError] = useState("");
  const [repos, setRepos] = useState<GitHubSelectableRepo[]>([]);
  const [installUrl, setInstallUrl] = useState("/auth/github/install");
  const [checkedKeys, setCheckedKeys] = useState<Record<string, boolean>>({});
  const [hadInitialActive, setHadInitialActive] = useState(false);

  const [query, setQuery] = useState("");
  const [ownerFilter, setOwnerFilter] = useState("all");

  // Fallback public repo quick-scan (when not connected or checking an external public OSS repo)
  const [showPublicScan, setShowPublicScan] = useState(false);
  const [publicSlug, setPublicSlug] = useState("");
  const [scanningPublic, setScanningPublic] = useState(false);

  const isGitHubConnected = Boolean(session.oauth_required && session.signed_in);

  const loadRepositories = useCallback(async () => {
    if (!isGitHubConnected) return;
    setLoadingRepos(true);
    setError("");
    try {
      const res = await api<GitHubReposResponse>("/api/v1/github/repositories");
      const list = res.repositories || [];
      setRepos(list);
      if (res.install_url) setInstallUrl(res.install_url);

      const anyActive = list.some((r) => r.checked);
      setHadInitialActive(anyActive);

      const nextChecked: Record<string, boolean> = {};
      if (anyActive) {
        for (const r of list) {
          if (r.checked) nextChecked[r.full_name.toLowerCase()] = true;
        }
      } else if (list.length > 0 && list.length <= 3) {
        // User specifically granted 1–3 repositories on GitHub — pre-check them for 1-click start!
        for (const r of list) {
          nextChecked[r.full_name.toLowerCase()] = true;
        }
      }
      setCheckedKeys(nextChecked);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not load your GitHub repositories.");
    } finally {
      setLoadingRepos(false);
    }
  }, [isGitHubConnected]);

  useEffect(() => {
    void loadRepositories();
  }, [loadRepositories]);

  const owners = useMemo(() => {
    const counts = new Map<string, number>();
    for (const r of repos) {
      counts.set(r.owner, (counts.get(r.owner) || 0) + 1);
    }
    return Array.from(counts.entries()).map(([owner, count]) => ({ owner, count }));
  }, [repos]);

  const filteredRepos = useMemo(() => {
    const q = query.trim().toLowerCase();
    return repos.filter((r) => {
      if (ownerFilter !== "all" && r.owner.toLowerCase() !== ownerFilter.toLowerCase()) {
        return false;
      }
      if (!q) return true;
      return r.full_name.toLowerCase().includes(q);
    });
  }, [ownerFilter, query, repos]);

  const selectedRepos = useMemo(
    () => repos.filter((r) => checkedKeys[r.full_name.toLowerCase()]),
    [checkedKeys, repos],
  );

  function toggleRepo(fullName: string) {
    const key = fullName.toLowerCase();
    setCheckedKeys((prev) => ({ ...prev, [key]: !prev[key] }));
  }

  function selectAllVisible() {
    setCheckedKeys((prev) => {
      const next = { ...prev };
      for (const r of filteredRepos) {
        next[r.full_name.toLowerCase()] = true;
      }
      return next;
    });
  }

  function clearVisible() {
    setCheckedKeys((prev) => {
      const next = { ...prev };
      for (const r of filteredRepos) {
        delete next[r.full_name.toLowerCase()];
      }
      return next;
    });
  }

  async function saveSelection() {
    setSaving(true);
    setError("");
    try {
      const payload = {
        selected: selectedRepos.map((r) => ({
          id: r.id,
          installation_id: r.installation_id,
          full_name: r.full_name,
          default_branch: r.default_branch,
          is_private: r.is_private,
        })),
      };
      const dash = await api<Dashboard>("/api/v1/github/repositories/selection", {
        method: "POST",
        body: JSON.stringify(payload),
      });
      setDashboard(dash);
      const count = selectedRepos.length;
      showToast(
        count === 0
          ? "Paused all repositories"
          : `TrimCI active on ${count} repositor${count === 1 ? "y" : "ies"}`,
      );
      onSaved?.();
      onClose?.();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not save repository selection.");
    } finally {
      setSaving(false);
    }
  }

  async function handleConnectGitHub() {
    setError("");
    setConnecting(true);
    try {
      await startGitHubConnect(session, "install");
    } catch (err) {
      setConnecting(false);
      setError(err instanceof Error ? err.message : "Could not connect to GitHub.");
    }
  }

  async function handlePublicScan(e: FormEvent) {
    e.preventDefault();
    const cleaned = publicSlug
      .trim()
      .replace(/^https?:\/\/github\.com\//i, "")
      .replace(/\/+$/, "")
      .replace(/\.git$/i, "");
    if (!/^[\w.-]+\/[\w.-]+$/.test(cleaned)) {
      setError("Enter owner/repository or a GitHub repository URL.");
      return;
    }
    setScanningPublic(true);
    setError("");
    try {
      const dash = await api<Dashboard>("/api/v1/audit-github", {
        method: "POST",
        body: JSON.stringify({ repo: cleaned }),
      });
      setDashboard(dash);
      const added = dash.repositories.find(
        (rv) => rv.repository.full_name.toLowerCase() === cleaned.toLowerCase(),
      );
      onSaved?.();
      onClose?.();
      if (added) {
        router.push(repoHref(added.repository.full_name));
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not scan that repository.");
    } finally {
      setScanningPublic(false);
    }
  }

  return (
    <div className={variant === "modal" ? "repo-picker repo-picker-modal" : "card repo-picker"}>
      <div className="repo-picker-head">
        <div>
          <div className="repo-picker-kicker">
            <GitHubMark size={14} />
            <span>GitHub Repositories</span>
          </div>
          <h2 id={headingId}>
            {isGitHubConnected ? "Choose where TrimCI runs" : "Connect GitHub to pick repositories"}
          </h2>
          <p className="repo-picker-sub">
            {isGitHubConnected
              ? "Check the repositories you want TrimCI to audit and monitor. That’s it — no secrets or tokens needed."
              : "Connect your GitHub account in one click, then check the repositories you want TrimCI to run on."}
          </p>
        </div>

        <div className="repo-picker-head-actions">
          {isGitHubConnected ? (
            <>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => void loadRepositories()}
                disabled={loadingRepos || saving}
                title="Refresh repository list from GitHub"
              >
                <RefreshCw size={14} className={loadingRepos ? "spin-icon" : ""} aria-hidden="true" />
                Refresh
              </button>
              <a href={installUrl} className="btn btn-sm">
                Add repos on GitHub
                <ArrowUpRight size={14} aria-hidden="true" />
              </a>
            </>
          ) : null}
          {variant === "modal" && onClose ? (
            <button
              type="button"
              className="repo-picker-close"
              onClick={onClose}
              disabled={saving || scanningPublic}
              aria-label="Close"
            >
              <X size={18} />
            </button>
          ) : null}
        </div>
      </div>

      {!isGitHubConnected ? (
        <div className="repo-picker-connect">
          <button
            type="button"
            className="btn btn-primary btn-lg repo-connect-cta"
            onClick={() => void handleConnectGitHub()}
            disabled={connecting}
          >
            {connecting ? (
              <>
                <Loader2 size={18} className="spin-icon" aria-hidden="true" />
                Connecting to GitHub…
              </>
            ) : (
              <>
                <GitHubMark size={18} />
                Connect GitHub & choose repositories
              </>
            )}
          </button>

          <div className="repo-public-toggle">
            <button
              type="button"
              className="text-action"
              onClick={() => setShowPublicScan((v) => !v)}
            >
              {showPublicScan ? "Hide public URL scan" : "Or scan a public repository by URL"}
              <ArrowRight size={13} />
            </button>
          </div>

          {showPublicScan ? (
            <form className="repo-public-form" onSubmit={(e) => void handlePublicScan(e)}>
              <input
                className="input"
                value={publicSlug}
                onChange={(e) => setPublicSlug(e.target.value)}
                placeholder="owner/repository (e.g. cli/cli)"
                aria-label="Public GitHub repository"
                required
                disabled={scanningPublic}
              />
              <button type="submit" className="btn" disabled={scanningPublic}>
                {scanningPublic ? "Scanning…" : "Scan public repo"}
              </button>
            </form>
          ) : null}

          {error ? (
            <p className="repo-picker-error" role="alert">
              {error}
            </p>
          ) : null}
        </div>
      ) : loadingRepos ? (
        <div className="repo-picker-empty">
          <Loader2 size={22} className="spin-icon" aria-hidden="true" />
          <p>Loading repositories from your GitHub account…</p>
        </div>
      ) : repos.length === 0 ? (
        <div className="repo-picker-empty">
          <FolderGit2 size={26} aria-hidden="true" />
          <h3>No repositories granted yet</h3>
          <p>
            Install the TrimCI GitHub App on your personal account or organization to list your repositories
            here.
          </p>
          <div className="actions" style={{ justifyContent: "center", marginTop: 12 }}>
            <a href={installUrl} className="btn btn-primary">
              <GitHubMark size={16} />
              Install TrimCI on GitHub
            </a>
            <button type="button" className="btn" onClick={() => void loadRepositories()}>
              <RefreshCw size={14} />
              Refresh list
            </button>
          </div>
          {error ? (
            <p className="repo-picker-error" role="alert">
              {error}
            </p>
          ) : null}
        </div>
      ) : (
        <>
          <div className="repo-picker-toolbar">
            <div className="repo-search-box">
              <Search size={14} aria-hidden="true" />
              <input
                type="search"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="Filter owner/repository…"
                aria-label="Filter repositories"
              />
            </div>

            {owners.length > 1 ? (
              <div className="repo-owner-pills" role="tablist" aria-label="Filter by GitHub owner">
                <button
                  type="button"
                  className={ownerFilter === "all" ? "owner-pill is-active" : "owner-pill"}
                  onClick={() => setOwnerFilter("all")}
                >
                  All <span>{repos.length}</span>
                </button>
                {owners.map((o) => (
                  <button
                    key={o.owner}
                    type="button"
                    className={ownerFilter === o.owner ? "owner-pill is-active" : "owner-pill"}
                    onClick={() => setOwnerFilter(o.owner)}
                  >
                    {o.owner} <span>{o.count}</span>
                  </button>
                ))}
              </div>
            ) : null}

            <div className="repo-bulk-btns">
              <button type="button" onClick={selectAllVisible} disabled={!filteredRepos.length || saving}>
                Select all
              </button>
              <span aria-hidden="true">·</span>
              <button type="button" onClick={clearVisible} disabled={!selectedRepos.length || saving}>
                Clear
              </button>
            </div>
          </div>

          <div className="repo-checklist" role="group" aria-label="Available GitHub repositories">
            {filteredRepos.length === 0 ? (
              <div className="empty-inline">No repositories match “{query}”.</div>
            ) : (
              filteredRepos.map((repo) => {
                const isChecked = Boolean(checkedKeys[repo.full_name.toLowerCase()]);
                return (
                  <label
                    key={repo.full_name}
                    className={isChecked ? "repo-check-row is-checked" : "repo-check-row"}
                  >
                    <input
                      type="checkbox"
                      checked={isChecked}
                      onChange={() => toggleRepo(repo.full_name)}
                      disabled={saving}
                    />
                    <span className="repo-checkbox-ui" aria-hidden="true">
                      {isChecked ? <Check size={13} strokeWidth={2.8} /> : null}
                    </span>

                    <span className="repo-check-main">
                      <span className="repo-check-title">
                        <span className="repo-check-owner">{repo.owner} /</span>{" "}
                        <strong>{repo.name}</strong>
                      </span>
                      <span className="repo-check-meta">
                        <span className="repo-vis-pill">
                          {repo.is_private ? (
                            <>
                              <Lock size={11} aria-hidden="true" /> Private
                            </>
                          ) : (
                            <>
                              <Globe size={11} aria-hidden="true" /> Public
                            </>
                          )}
                        </span>
                        <span className="repo-branch-pill">
                          <GitBranch size={11} aria-hidden="true" />
                          {repo.default_branch}
                        </span>
                        {repo.checked ? <span className="repo-active-pill">Running</span> : null}
                      </span>
                    </span>
                  </label>
                );
              })
            )}
          </div>

          {error ? (
            <p className="repo-picker-error" role="alert">
              {error}
            </p>
          ) : null}

          <div className="repo-picker-foot">
            <div className="repo-picker-count">
              <strong>{selectedRepos.length}</strong> of {repos.length}{" "}
              {repos.length === 1 ? "repository" : "repositories"} checked
            </div>
            <div className="repo-picker-foot-actions">
              {variant === "modal" && onClose ? (
                <button type="button" className="btn" onClick={onClose} disabled={saving}>
                  Cancel
                </button>
              ) : (
                <Link href="/audit" className="btn">
                  Paste YAML instead
                </Link>
              )}
              <button
                type="button"
                className="btn btn-primary"
                onClick={() => void saveSelection()}
                disabled={saving || (selectedRepos.length === 0 && !hadInitialActive)}
              >
                {saving ? (
                  <>
                    <Loader2 size={15} className="spin-icon" aria-hidden="true" />
                    Auditing selected repositories…
                  </>
                ) : selectedRepos.length === 0 ? (
                  "Pause all repositories"
                ) : (
                  <>
                    <Check size={15} aria-hidden="true" />
                    {hadInitialActive
                      ? `Save & run on ${selectedRepos.length} ${selectedRepos.length === 1 ? "repo" : "repos"}`
                      : `Run TrimCI on ${selectedRepos.length} ${selectedRepos.length === 1 ? "repo" : "repos"}`}
                  </>
                )}
              </button>
            </div>
          </div>
        </>
      )}
    </div>
  );
}
