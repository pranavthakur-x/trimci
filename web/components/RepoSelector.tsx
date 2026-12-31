"use client";

import Link from "next/link";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  ArrowUpRight,
  Check,
  FolderGit2,
  Loader2,
  RefreshCw,
  Search,
  X,
} from "lucide-react";
import { api } from "@/lib/api";
import type {
  Dashboard,
  GitHubReposResponse,
  GitHubSelectableRepo,
} from "@/lib/types";
import { useWorkspace } from "./WorkspaceProvider";

type RepoSelectorProps = {
  variant?: "inline" | "modal";
  headingId?: string;
  onClose?: () => void;
  onSaved?: () => void;
};
const needsScan = (repo: GitHubSelectableRepo) =>
  repo.backfill_status !== "completed" && repo.backfill_status !== "scanning";

export function RepoSelector({
  variant = "inline",
  headingId,
  onClose,
  onSaved,
}: RepoSelectorProps) {
  const { session, setDashboard, showToast, refreshSession } = useWorkspace();
  const [repos, setRepos] = useState<GitHubSelectableRepo[]>([]);
  const [checked, setChecked] = useState<Record<string, boolean>>({});
  const [status, setStatus] = useState<"idle" | "loading" | "ready" | "error">(
    "idle",
  );
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const [checking, setChecking] = useState(false);
  const [configError, setConfigError] = useState("");
  const [query, setQuery] = useState("");
  const [ownerFilter, setOwnerFilter] = useState("all");
  const [local, setLocal] = useState(false);
  const [discoveredSlug, setDiscoveredSlug] = useState("");
  const request = useRef<AbortController | null>(null);
  const saveRequest = useRef<AbortController | null>(null);
  const appConfigured = session.github_app_configured === true;
  // Older servers only expose app configuration; do not guess that an unconfigured app can list repositories.
  const canList =
    session.signed_in &&
    (session.github_app_login ?? session.github_app_configured) === true;
  const slugCandidate = session.github_app_slug || discoveredSlug;
  const slug =
    slugCandidate && /^[a-zA-Z0-9-]+$/.test(slugCandidate) ? slugCandidate : "";
  const providedInstallURL = session.github_install_url || "";
  const safeInstallURL =
    providedInstallURL === "/auth/github/install" ||
    /^https:\/\/github\.com\/apps\/[a-zA-Z0-9-]+\/installations\/new\/?$/.test(
      providedInstallURL,
    )
      ? providedInstallURL
      : "";
  const installHref =
    appConfigured && (slug || safeInstallURL)
      ? "/auth/github/install"
      : slug
        ? `https://github.com/apps/${slug}/installations/new`
        : safeInstallURL.startsWith("https://")
          ? safeInstallURL
          : "";
  const credits = session.workspace?.credits ?? 0;
  const workspaceID = session.workspace?.id;

  useEffect(() => {
    setLocal(
      ["localhost", "127.0.0.1", "[::1]"].includes(window.location.hostname),
    );
  }, []);
  const load = useCallback(async () => {
    if (!canList || !workspaceID) return;
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    setStatus("loading");
    setError("");
    try {
      const result = await api<GitHubReposResponse>(
        "/api/v1/github/repositories",
        { signal: controller.signal },
      );
      if (controller.signal.aborted) return;
      const list = result.repositories || [];
      setDiscoveredSlug(result.app_slug || "");
      setRepos(list);
      setChecked(
        Object.fromEntries(
          list
            .filter((r) => r.checked)
            .map((r) => [r.full_name.toLowerCase(), true]),
        ),
      );
      setStatus("ready");
    } catch (e) {
      if (!controller.signal.aborted) {
        setError(
          e instanceof Error ? e.message : "Could not load repositories.",
        );
        setStatus("error");
      }
    } finally {
      if (request.current === controller) request.current = null;
    }
  }, [canList, workspaceID]);
  useEffect(() => {
    setRepos([]);
    setDiscoveredSlug("");
    setChecked({});
    setQuery("");
    setOwnerFilter("all");
    setStatus("idle");
    void load();
    return () => {
      request.current?.abort();
      request.current = null;
      saveRequest.current?.abort();
      saveRequest.current = null;
    };
  }, [load]);
  const selected = useMemo(
    () => repos.filter((r) => checked[r.full_name.toLowerCase()]),
    [repos, checked],
  );
  const owners = useMemo(() => {
    const counts = new Map<string, number>();
    for (const repo of repos)
      counts.set(repo.owner, (counts.get(repo.owner) || 0) + 1);
    return Array.from(counts, ([owner, count]) => ({ owner, count }));
  }, [repos]);
  const visible = useMemo(
    () =>
      repos.filter(
        (repo) =>
          (ownerFilter === "all" ||
            repo.owner.toLowerCase() === ownerFilter.toLowerCase()) &&
          repo.full_name.toLowerCase().includes(query.trim().toLowerCase()),
      ),
    [repos, query, ownerFilter],
  );
  const cost = selected.filter(needsScan).length;
  const insufficient = cost > credits;
  const hasActive = repos.some((r) => r.checked);
  const canSave =
    !saving &&
    (selected.length > 0 || hasActive) &&
    !insufficient &&
    (cost === 0 || appConfigured);
  async function save() {
    if (!canSave) return;
    const controller = new AbortController();
    saveRequest.current = controller;
    setSaving(true);
    setError("");
    try {
      const dashboard = await api<Dashboard>(
        "/api/v1/github/repositories/selection",
        {
          method: "POST",
          signal: controller.signal,
          body: JSON.stringify({
            selected: selected.map((r) => ({
              id: r.id,
              installation_id: r.installation_id,
              full_name: r.full_name,
              default_branch: r.default_branch,
              is_private: r.is_private,
            })),
          }),
        },
      );
      if (controller.signal.aborted) return;
      setDashboard(dashboard);
      void refreshSession();
      showToast(
        selected.length ? "Repository selection saved" : "Repositories paused",
      );
      onSaved?.();
      onClose?.();
    } catch (e) {
      if (!controller.signal.aborted)
        setError(
          e instanceof Error
            ? e.message
            : "Could not save repository selection.",
        );
    } finally {
      if (saveRequest.current === controller) {
        saveRequest.current = null;
        setSaving(false);
      }
    }
  }
  async function checkConfig() {
    setChecking(true);
    setConfigError("");
    try {
      await refreshSession();
      if (canList) await load();
    } catch (e) {
      setConfigError(
        e instanceof Error ? e.message : "Could not refresh configuration.",
      );
    } finally {
      setChecking(false);
    }
  }
  return (
    <div
      className={
        variant === "modal"
          ? "repo-picker repo-picker-modal"
          : "card repo-picker"
      }
    >
      <div className="repo-picker-head">
        <div>
          <div className="repo-picker-kicker">
            <FolderGit2 size={15} /> GitHub repositories
          </div>
          <h2 id={headingId}>Select repositories</h2>
          <p className="repo-picker-sub">
            Choose the repositories for this organization. A new or failed scan
            uses 1 credit. {credits} credits available.{" "}
            <Link href="/settings#billing">View credits</Link>
          </p>
        </div>
        {onClose && (
          <button
            type="button"
            className="repo-picker-close"
            onClick={onClose}
            disabled={saving}
            aria-label="Close"
          >
            <X size={18} />
          </button>
        )}
      </div>
      {!appConfigured && (
        <div className="repo-setup-notice">
          <strong>GitHub App signing is not configured</strong>
          <p>
            {local ? (
              <>
                From the repository root, run <code>make setup-github-app</code>{" "}
                and enter the app ID, slug, and path to its .pem file in the
                terminal.
              </>
            ) : (
              "Ask an administrator to configure the GitHub App signing credentials."
            )}{" "}
            Repository scans are unavailable until setup is complete.
          </p>
          {configError && (
            <p role="alert" className="repo-picker-error">
              {configError}
            </p>
          )}
          <button
            type="button"
            className="btn btn-sm"
            onClick={() => void checkConfig()}
            disabled={checking}
          >
            {checking ? "Checking…" : "Check again"}
          </button>
        </div>
      )}
      {!canList ? (
        <div className="repo-picker-empty">
          <FolderGit2 size={24} />
          <h3>Repository access unavailable</h3>
          <p>
            {appConfigured
              ? "Reconnect GitHub to browse installations."
              : "Complete GitHub App setup to browse installed repositories."}
          </p>
          {installHref ? (
            <a className="btn" href={installHref}>
              Manage GitHub App <ArrowUpRight size={14} />
            </a>
          ) : (
            <p>Ask your administrator for the GitHub App installation link.</p>
          )}
        </div>
      ) : status === "loading" || status === "idle" ? (
        <div className="repo-picker-empty">
          <Loader2 size={22} className="spin-icon" />
          <p>Loading repositories from GitHub…</p>
        </div>
      ) : status === "error" ? (
        <div className="repo-picker-empty">
          <h3>Could not load repositories</h3>
          <p role="alert">{error}</p>
          <button type="button" className="btn" onClick={() => void load()}>
            <RefreshCw size={14} /> Try again
          </button>
        </div>
      ) : repos.length === 0 ? (
        <div className="repo-picker-empty">
          <FolderGit2 size={24} />
          <h3>No installed repositories found</h3>
          <p>
            Install the GitHub App or grant it access to repositories, then
            refresh.
          </p>
          {local && (
            <p>
              App owners: grant repository read access to metadata, contents,
              Actions, and pull requests.{" "}
              {slug && (
                <a
                  href={`https://github.com/settings/apps/${slug}/permissions`}
                  target="_blank"
                  rel="noreferrer"
                >
                  Review app permissions ↗
                </a>
              )}
            </p>
          )}
          <div className="actions">
            {installHref ? (
              <a className="btn btn-primary" href={installHref}>
                Install or manage on GitHub <ArrowUpRight size={14} />
              </a>
            ) : (
              <p>Ask your administrator for the installation link.</p>
            )}
            <button type="button" className="btn" onClick={() => void load()}>
              <RefreshCw size={14} /> Refresh
            </button>
          </div>
        </div>
      ) : (
        <>
          <div className="repo-picker-toolbar">
            <div className="repo-picker-toolbar-row">
              <label className="repo-search-box">
                <Search size={14} />
                <input
                  type="search"
                  aria-label="Filter repositories"
                  placeholder="Filter repositories…"
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                />
              </label>
              <div className="repo-toolbar-actions">
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => void load()}
                  disabled={saving}
                >
                  <RefreshCw size={14} /> Refresh
                </button>
                {installHref && (
                  <a href={installHref} className="btn btn-sm">
                    Manage on GitHub <ArrowUpRight size={14} />
                  </a>
                )}
              </div>
            </div>
            <div className="repo-picker-toolbar-row">
              {owners.length > 1 ? (
                <div
                  className="repo-owner-pills"
                  role="group"
                  aria-label="Filter by GitHub owner"
                >
                  <button
                    type="button"
                    className={
                      ownerFilter === "all"
                        ? "owner-pill is-active"
                        : "owner-pill"
                    }
                    aria-pressed={ownerFilter === "all"}
                    onClick={() => setOwnerFilter("all")}
                  >
                    All <span>{repos.length}</span>
                  </button>
                  {owners.map(({ owner, count }) => (
                    <button
                      key={owner}
                      type="button"
                      className={
                        ownerFilter === owner
                          ? "owner-pill is-active"
                          : "owner-pill"
                      }
                      aria-pressed={ownerFilter === owner}
                      onClick={() => setOwnerFilter(owner)}
                    >
                      {owner} <span>{count}</span>
                    </button>
                  ))}
                </div>
              ) : (
                <span className="repo-visible-note">
                  {visible.length} available
                </span>
              )}
              <div className="repo-bulk-btns">
                <button
                  type="button"
                  onClick={() =>
                    setChecked((old) => ({
                      ...old,
                      ...Object.fromEntries(
                        visible.map((r) => [r.full_name.toLowerCase(), true]),
                      ),
                    }))
                  }
                >
                  Select visible
                </button>
                <span>·</span>
                <button
                  type="button"
                  onClick={() =>
                    setChecked((old) => {
                      const next = { ...old };
                      for (const repo of visible)
                        delete next[repo.full_name.toLowerCase()];
                      return next;
                    })
                  }
                >
                  Clear visible
                </button>
              </div>
            </div>
          </div>
          <div
            className="repo-checklist"
            role="group"
            aria-label="Available GitHub repositories"
          >
            {visible.length ? (
              visible.map((repo) => {
                const selected = Boolean(checked[repo.full_name.toLowerCase()]);
                return (
                  <label
                    key={repo.id}
                    className={
                      selected ? "repo-check-row is-checked" : "repo-check-row"
                    }
                  >
                    <input
                      type="checkbox"
                      checked={selected}
                      disabled={saving}
                      onChange={() =>
                        setChecked((old) => ({
                          ...old,
                          [repo.full_name.toLowerCase()]: !selected,
                        }))
                      }
                    />
                    <span className="repo-checkbox-ui">
                      {selected && <Check size={13} />}
                    </span>
                    <span className="repo-check-main">
                      <span className="repo-check-title">
                        <strong>{repo.full_name}</strong>
                      </span>
                      <span className="repo-check-meta">
                        {repo.is_private ? "Private" : "Public"} ·{" "}
                        {repo.default_branch} ·{" "}
                        {needsScan(repo)
                          ? "1 credit to scan"
                          : repo.backfill_status === "scanning"
                            ? "Scanning"
                            : "Previously scanned"}
                        {repo.checked ? " · Active" : ""}
                      </span>
                    </span>
                  </label>
                );
              })
            ) : (
              <div className="empty-inline">
                No repositories match “{query}”.
              </div>
            )}
          </div>
          {error && (
            <p className="repo-picker-error" role="alert">
              {error}
            </p>
          )}
          <div className="repo-picker-foot">
            <div className="repo-picker-count">
              <strong>{selected.length}</strong> selected · {cost}{" "}
              {cost === 1 ? "credit" : "credits"} to scan · {credits} available
              {(insufficient || credits === 0) && (
                <>
                  {" "}
                  ·{" "}
                  {session.billing_configured ? (
                    <Link href="/settings#billing">Add credits</Link>
                  ) : (
                    <span>
                      Credit purchases are unavailable; contact your
                      administrator.
                    </span>
                  )}
                </>
              )}
              {cost > 0 && !appConfigured && (
                <p>Configure GitHub App signing to start scans.</p>
              )}
            </div>
            <div className="repo-picker-foot-actions">
              {onClose && (
                <button
                  type="button"
                  className="btn"
                  onClick={onClose}
                  disabled={saving}
                >
                  Cancel
                </button>
              )}
              <button
                type="button"
                className="btn btn-primary"
                disabled={!canSave}
                onClick={() => void save()}
              >
                {saving
                  ? "Saving…"
                  : selected.length
                    ? "Save selection"
                    : "Pause all repositories"}
              </button>
            </div>
          </div>
        </>
      )}
    </div>
  );
}
