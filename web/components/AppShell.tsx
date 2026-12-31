"use client";
import "../app/auth-pages.css";

import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import { useEffect, useMemo, useState } from "react";
import {
  Command,
  FileSearch,
  FolderGit2,
  LayoutDashboard,
  Search,
  Settings,
} from "lucide-react";
import { AnimatePresence, motion } from "motion/react";
import { Brand } from "./Brand";
import { SPRING_SNAPPY, ToastMotion } from "./MotionPrimitives";
import { useWorkspace } from "./WorkspaceProvider";
import { api } from "@/lib/api";
import {
  displayTitle,
  openIssueCount,
  repoHref,
  splitRepo,
} from "@/lib/format";

const NAV = [
  {
    href: "/app",
    label: "Overview",
    icon: LayoutDashboard,
    match: (path: string) => path === "/app",
  },
  {
    href: "/audit",
    label: "Workflow review",
    short: "Review",
    icon: FileSearch,
    match: (path: string) => path.startsWith("/audit"),
  },
  {
    href: "/settings",
    label: "Settings",
    icon: Settings,
    match: (path: string) => path.startsWith("/settings"),
  },
];

export function AppShell({ children }: { children: React.ReactNode }) {
  const pathname = usePathname();
  const router = useRouter();
  const { session, dashboard, toast, loading, refresh } = useWorkspace();
  const [orgName, setOrgName] = useState("");
  const [orgError, setOrgError] = useState("");
  const [switching, setSwitching] = useState(false);
  useEffect(() => {
    if (!loading && !session.signed_in) router.replace("/login");
    else if (!loading && sessionStorage.getItem("trimci_join_token"))
      router.replace("/join");
  }, [loading, session.signed_in, router]);
  async function createOrg(e: React.FormEvent) {
    e.preventDefault();
    setOrgError("");
    try {
      await api("/api/v1/teams/create", {
        method: "POST",
        body: JSON.stringify({ name: orgName.trim() }),
      });
      await refresh();
    } catch (e) {
      setOrgError(
        e instanceof Error ? e.message : "Could not create organization",
      );
    }
  }
  async function switchOrg(id: string) {
    setSwitching(true);
    try {
      await api("/api/v1/teams/switch", {
        method: "POST",
        body: JSON.stringify({ id }),
      });
      // Reload after the workspace cookie changes so no previous modal, query,
      // or repository data survives into the new workspace.
      window.location.assign("/app");
    } catch (e) {
      setOrgError(
        e instanceof Error ? e.message : "Could not switch organization",
      );
      setSwitching(false);
    }
  }
  const repos = useMemo(
    () => dashboard?.repositories || [],
    [dashboard?.repositories],
  );

  const [cmdOpen, setCmdOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [selected, setSelected] = useState(0);

  useEffect(() => {
    function onKeyDown(e: KeyboardEvent) {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setCmdOpen((v) => !v);
      } else if (e.key === "Escape") {
        setCmdOpen(false);
      }
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  const cmdItems = useMemo(() => {
    const items: Array<{
      id: string;
      label: string;
      meta: string;
      href: string;
    }> = [
      {
        id: "nav-app",
        label: "Workspace Overview",
        meta: "Page",
        href: "/app",
      },
      {
        id: "nav-audit",
        label: "Review a workflow",
        meta: "Page",
        href: "/audit",
      },
      {
        id: "nav-settings",
        label: "Workspace Settings & Slack",
        meta: "Preferences",
        href: "/settings",
      },
      { id: "nav-site", label: "Public Website", meta: "Landing", href: "/" },
    ];
    for (const rv of repos) {
      items.push({
        id: `repo-${rv.repository.id}`,
        label: rv.repository.full_name,
        meta: `${openIssueCount(dashboard!, rv.repository.id)} open`,
        href: repoHref(rv.repository.full_name),
      });
    }
    for (const f of (dashboard?.findings || []).slice(0, 12)) {
      const rv = repos.find((r) => r.repository.id === f.repo_id);
      if (!rv) continue;
      items.push({
        id: `f-${f.id}`,
        label: displayTitle(f),
        meta: `${splitRepo(rv.repository.full_name).name} · ${f.est_monthly_savings_usd > 0 ? "$" + f.est_monthly_savings_usd.toFixed(2) + "/mo" : "Unpriced"}`,
        href: repoHref(
          rv.repository.full_name,
          `/issues/${encodeURIComponent(f.id)}`,
        ),
      });
    }
    const q = query.trim().toLowerCase();
    if (!q) return items.slice(0, 10);
    return items
      .filter(
        (it) =>
          it.label.toLowerCase().includes(q) ||
          it.meta.toLowerCase().includes(q),
      )
      .slice(0, 10);
  }, [dashboard, query, repos]);

  if (loading || switching || !session.signed_in)
    return <div className="page-body">Loading workspace…</div>;
  if (!session.workspace)
    return (
      <main className="auth-page">
        <div className="auth-scenery" aria-hidden="true" />
        <header className="auth-mast">
          <Brand />
        </header>
        <div className="auth-stage">
          <div className="auth-frame">
            <div className="auth-card">
              <div className="auth-pill">Your workspace</div>
              <h1>
                {session.workspaces?.length
                  ? "Choose an organization"
                  : "Create an organization"}
              </h1>
              {Boolean(session.workspaces?.length) && (
                <div className="auth-org-list">
                  {(session.workspaces || []).map((w) => (
                    <button
                      key={w.id}
                      type="button"
                      className="auth-org-item"
                      onClick={() => void switchOrg(w.id)}
                    >
                      <span className="auth-org-name">{w.name}</span>
                      <span className="auth-org-meta">
                        {w.role} · {w.credits} credits
                      </span>
                    </button>
                  ))}
                </div>
              )}
              <p className="auth-lead">
                Create a workspace for your team, or open an invitation link to
                join an existing organization.
              </p>
              <form
                className="settings-form auth-org-form"
                onSubmit={createOrg}
              >
                <label htmlFor="org-name">Organization name</label>
                <input
                  id="org-name"
                  className="input"
                  placeholder="e.g. Acme Engineering"
                  value={orgName}
                  onChange={(e) => setOrgName(e.target.value)}
                  required
                />
                <button className="auth-github-btn">Create organization</button>
              </form>
              {orgError && (
                <p className="auth-alert" role="alert">
                  {orgError}
                </p>
              )}
              <div className="auth-footer">
                <span>Signed in as @{session.login}</span>
                <form method="post" action="/auth/logout">
                  <button type="submit" className="logout-button">
                    Sign out
                  </button>
                </form>
              </div>
            </div>
          </div>
        </div>
      </main>
    );
  return (
    <div className="app">
      <aside className="sidebar">
        <div className="sidebar-top">
          <Brand />
          <div className="side-workspace">
            <label htmlFor="workspace-switch" className="side-label">
              Organization
            </label>
            <select
              id="workspace-switch"
              className="input"
              value={session.workspace.id}
              onChange={(e) => void switchOrg(e.target.value)}
            >
              {(session.workspaces || []).map((w) => (
                <option key={w.id} value={w.id}>
                  {w.name}
                </option>
              ))}
            </select>
            <div className="muted">
              {session.workspace.credits} credits · {session.workspace.role}
            </div>
            <Link href="/settings">Manage organization</Link>
          </div>
          <button
            type="button"
            className="cmd-trigger"
            onClick={() => setCmdOpen(true)}
            aria-label="Open command menu"
          >
            <Search size={13} aria-hidden="true" />
            <span>Jump to…</span>
            <kbd>⌘K</kbd>
          </button>
        </div>

        <nav className="side-nav" aria-label="Primary">
          <div className="side-group">
            {NAV.map((item) => {
              const Icon = item.icon;
              const isActive = item.match(pathname);
              return (
                <Link
                  key={item.href}
                  href={item.href}
                  className="side-link"
                  aria-current={isActive ? "page" : undefined}
                >
                  {isActive ? (
                    <motion.span
                      layoutId="sidebar-active-pill"
                      className="side-active-bg"
                      transition={SPRING_SNAPPY}
                    />
                  ) : null}
                  <span className="side-link-main">
                    <Icon size={15} aria-hidden="true" />
                    {item.label}
                  </span>
                </Link>
              );
            })}
          </div>
          <div className="side-group">
            <div className="side-label-row">
              <div className="side-label">Repositories</div>
              {(session.workspace.role === "owner" ||
                session.workspace.role === "admin") && (
                <Link
                  className="side-manage-link"
                  href="/app?select_repos=1"
                  title="Choose repositories"
                >
                  Select
                </Link>
              )}
            </div>
            {!repos.length &&
              (session.workspace.role === "owner" ||
                session.workspace.role === "admin") && (
                <Link className="side-link" href="/app?select_repos=1">
                  <span className="side-link-main">
                    <FolderGit2 size={15} aria-hidden="true" />
                    Select repositories
                  </span>
                </Link>
              )}
            <div className="side-repos">
              {repos.map((rv) => {
                const { owner, name } = splitRepo(rv.repository.full_name);
                const href = `/repos/${encodeURIComponent(owner)}/${encodeURIComponent(name)}`;
                const open = dashboard
                  ? openIssueCount(dashboard, rv.repository.id)
                  : 0;
                const isScanning = rv.repository.backfill_status === "scanning";
                const isActive =
                  pathname === href || pathname.startsWith(href + "/");
                return (
                  <Link
                    key={rv.repository.id}
                    href={href}
                    className="side-link side-repo"
                    aria-current={isActive ? "page" : undefined}
                    title={rv.repository.full_name}
                  >
                    {isActive ? (
                      <motion.span
                        layoutId="sidebar-active-pill"
                        className="side-active-bg"
                        transition={SPRING_SNAPPY}
                      />
                    ) : null}
                    <span className="side-link-main">
                      <FolderGit2 size={15} aria-hidden="true" />
                      <span className="side-repo-copy">
                        <span className="side-repo-name">{name}</span>
                        <span className="side-repo-owner">
                          {owner}
                          {isScanning ? " · Scanning…" : ""}
                        </span>
                      </span>
                    </span>
                    {open > 0 ? (
                      <span className="side-count">{open}</span>
                    ) : null}
                  </Link>
                );
              })}
            </div>
          </div>
        </nav>

        <div className="side-foot">
          <div className="side-scenery" aria-hidden="true" />
          {session.signed_in ? (
            <div className="side-account">
              <span className="side-user">@{session.login}</span>
              <form method="post" action="/auth/logout">
                <button type="submit" className="logout-button">
                  Sign out
                </button>
              </form>
            </div>
          ) : (
            <Link className="side-account" href="/login">
              <span className="side-user-dot" aria-hidden="true" />
              Sign in
            </Link>
          )}
        </div>
      </aside>

      <div className="stage">
        <header className="mobile-bar">
          <div className="mobile-top">
            <Brand />
            <div className="mobile-account-actions">
              <form method="post" action="/auth/logout">
                <button type="submit" className="logout-button">
                  Sign out
                </button>
              </form>
              <button
                type="button"
                className="btn btn-sm"
                aria-label="Open command menu"
                onClick={() => setCmdOpen(true)}
              >
                <Search size={15} /> Search
              </button>
            </div>
          </div>
          <div className="mobile-workspace">
            <label htmlFor="mobile-workspace" className="sr-only">
              Organization
            </label>
            <select
              id="mobile-workspace"
              className="input"
              value={session.workspace.id}
              onChange={(e) => void switchOrg(e.target.value)}
            >
              {(session.workspaces || []).map((w) => (
                <option key={w.id} value={w.id}>
                  {w.name}
                </option>
              ))}
            </select>
            <Link className="mobile-credits-pill" href="/settings#billing">
              {session.workspace.credits} credits · {session.workspace.role}
            </Link>
          </div>
          <nav className="mobile-nav" aria-label="Primary">
            {NAV.map((item) => {
              const Icon = item.icon;
              return (
                <Link
                  key={item.href}
                  href={item.href}
                  aria-current={item.match(pathname) ? "page" : undefined}
                >
                  <Icon size={15} aria-hidden="true" />
                  {item.short ?? item.label}
                </Link>
              );
            })}
          </nav>
        </header>
        <div className="stage-panel">{children}</div>
      </div>

      <ToastMotion text={toast} />

      <AnimatePresence>
        {cmdOpen ? (
          <motion.div
            className="cmd-backdrop"
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            exit={{ opacity: 0 }}
            transition={{ duration: 0.14 }}
            onClick={() => setCmdOpen(false)}
          >
            <motion.div
              className="cmd-dialog"
              role="dialog"
              aria-modal="true"
              aria-label="Command menu"
              initial={{ opacity: 0, scale: 0.96, y: -8 }}
              animate={{ opacity: 1, scale: 1, y: 0 }}
              exit={{ opacity: 0, scale: 0.97, y: -4 }}
              transition={SPRING_SNAPPY}
              onClick={(e) => e.stopPropagation()}
            >
              <div className="cmd-input-row">
                <Command size={15} aria-hidden="true" />
                <input
                  autoFocus
                  aria-label="Jump to a page or issue"
                  onKeyDown={(event) => {
                    if (!cmdItems.length) return;
                    if (event.key === "Enter") {
                      router.push(cmdItems[selected]?.href || cmdItems[0].href);
                      setCmdOpen(false);
                      setQuery("");
                      setSelected(0);
                    }
                    if (["ArrowUp", "ArrowDown"].includes(event.key)) {
                      event.preventDefault();
                      const next =
                        (selected +
                          (event.key === "ArrowDown" ? 1 : -1) +
                          cmdItems.length) %
                        cmdItems.length;
                      setSelected(next);
                      document
                        .getElementById("destination-" + next)
                        ?.scrollIntoView({ block: "nearest" });
                    }
                  }}
                  className="cmd-input"
                  value={query}
                  onChange={(e) => {
                    setQuery(e.target.value);
                    setSelected(0);
                  }}
                  placeholder="Jump to repository, finding, or tool…"
                />
                <kbd>ESC</kbd>
              </div>
              <div className="cmd-list">
                {cmdItems.map((it, i) => (
                  <button
                    key={it.id}
                    type="button"
                    id={"destination-" + i}
                    className={selected === i ? "cmd-row selected" : "cmd-row"}
                    onClick={() => {
                      setCmdOpen(false);
                      setQuery("");
                      router.push(it.href);
                    }}
                  >
                    <span>{it.label}</span>
                    <span className="cmd-meta">{it.meta}</span>
                  </button>
                ))}
                {!cmdItems.length ? (
                  <div className="cmd-empty">No matching destinations.</div>
                ) : null}
              </div>
            </motion.div>
          </motion.div>
        ) : null}
      </AnimatePresence>
    </div>
  );
}
