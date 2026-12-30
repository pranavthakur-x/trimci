"use client";

import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import { useEffect, useMemo, useState } from "react";
import { Command, FileSearch, FolderGit2, GitCompare, LayoutDashboard, Search, Settings } from "lucide-react";
import { AnimatePresence, motion } from "motion/react";
import { Brand } from "./Brand";
import { SPRING_SNAPPY, ToastMotion } from "./MotionPrimitives";
import { useWorkspace } from "./WorkspaceProvider";
import { displayTitle, openIssueCount, repoHref, splitRepo } from "@/lib/format";

const NAV = [
  { href: "/app", label: "Overview", icon: LayoutDashboard, match: (path: string) => path === "/app" },
  {
    href: "/audit",
    label: "Workflow review",
    short: "Review",
    icon: FileSearch,
    match: (path: string) => path.startsWith("/audit"),
  },
  {
    href: "/compare",
    label: "Compare workflows",
    short: "Compare",
    icon: GitCompare,
    match: (path: string) => path.startsWith("/compare"),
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
  const { session, dashboard, toast } = useWorkspace();
  const repos = useMemo(() => dashboard?.repositories || [], [dashboard?.repositories]);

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
    const items: Array<{ id: string; label: string; meta: string; href: string }> = [
      { id: "nav-app", label: "Workspace Overview", meta: "Page", href: "/app" },
      { id: "nav-audit", label: "Review a workflow", meta: "Page", href: "/audit" },
      { id: "nav-compare", label: "Compare workflows", meta: "Page", href: "/compare" },
      { id: "nav-settings", label: "Workspace Settings & Slack", meta: "Preferences", href: "/settings" },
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
        href: repoHref(rv.repository.full_name, `/issues/${encodeURIComponent(f.id)}`),
      });
    }
    const q = query.trim().toLowerCase();
    if (!q) return items.slice(0, 10);
    return items
      .filter((it) => it.label.toLowerCase().includes(q) || it.meta.toLowerCase().includes(q))
      .slice(0, 10);
  }, [dashboard, query, repos]);

  return (
    <div className="app">
      <aside className="sidebar">
        <div className="sidebar-top">
          <Brand />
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
              <Link className="side-manage-link" href="/app?select_repos=1" title="Choose repositories">
                {session.oauth_required && session.signed_in ? "Select" : "Connect"}
              </Link>
            </div>
            {!repos.length && (
              <Link className="side-link" href="/app?select_repos=1">
                + {session.oauth_required && session.signed_in ? "Select repositories" : "Connect GitHub"}
              </Link>
            )}
            <div className="side-repos">
              {repos.map((rv) => {
                const { owner, name } = splitRepo(rv.repository.full_name);
                const href = `/repos/${encodeURIComponent(owner)}/${encodeURIComponent(name)}`;
                const open = dashboard ? openIssueCount(dashboard, rv.repository.id) : 0;
                const isScanning = rv.repository.backfill_status === "scanning";
                const isActive = pathname === href || pathname.startsWith(href + "/");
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
                          {rv.is_sample ? " · Sample" : isScanning ? " · Scanning…" : ""}
                        </span>
                      </span>
                    </span>
                    {open > 0 ? <span className="side-count">{open}</span> : null}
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
              {/* eslint-disable-next-line @next/next/no-html-link-for-pages */}
              <a href="/auth/logout">Sign out</a>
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
            <button
              type="button"
              className="btn btn-sm"
              aria-label="Open command menu"
              onClick={() => setCmdOpen(true)}
            >
              <Search size={15} /> Search
            </button>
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
                        (selected + (event.key === "ArrowDown" ? 1 : -1) + cmdItems.length) % cmdItems.length;
                      setSelected(next);
                      document.getElementById("destination-" + next)?.scrollIntoView({ block: "nearest" });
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
                {!cmdItems.length ? <div className="cmd-empty">No matching destinations.</div> : null}
              </div>
            </motion.div>
          </motion.div>
        ) : null}
      </AnimatePresence>
    </div>
  );
}
