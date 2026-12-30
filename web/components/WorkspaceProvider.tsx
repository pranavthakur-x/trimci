"use client";

import { createContext, useCallback, useContext, useEffect, useMemo, useState } from "react";
import { usePathname } from "next/navigation";
import { api } from "@/lib/api";
import type { Dashboard, Session } from "@/lib/types";

type WorkspaceState = {
  session: Session;
  dashboard: Dashboard | null;
  loading: boolean;
  error: string;
  toast: string;
  refresh: () => Promise<void>;
  setDashboard: (dash: Dashboard) => void;
  showToast: (msg: string) => void;
};

const emptySession: Session = {
  oauth_required: false,
  signed_in: false,
  login: "",
  orgs: [],
  billing_configured: false,
  ai_configured: false,
};

const WorkspaceContext = createContext<WorkspaceState | null>(null);

export function WorkspaceProvider({ children }: { children: React.ReactNode }) {
  const path = usePathname();
  const isMarketingOrAuth = path === "/" || path === "/login" || path === "/register";
  const needsDashboard = !isMarketingOrAuth;
  const [session, setSession] = useState<Session>(emptySession);
  const [dashboard, setDashboard] = useState<Dashboard | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [toast, setToast] = useState("");

  const showToast = useCallback((msg: string) => {
    setToast(msg);
    window.setTimeout(() => setToast(""), 2800);
  }, []);

  const refresh = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const nextSession = await api<Session>("/api/v1/session");
      setSession(nextSession);
      if (!needsDashboard) return;
      if (nextSession.oauth_required && !nextSession.signed_in) {
        setDashboard({
          realized_monthly_usd: 0,
          pending_monthly_usd: 0,
          pending_mins_saved: 0,
          repo_count: 0,
          repositories: [],
          findings: [],
          prs: [],
          realized_savings: [],
          probe_snippet_yaml: "",
        });
        return;
      }
      const dash = await api<Dashboard>("/api/v1/dashboard");
      setDashboard(dash);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not load repositories");
    } finally {
      setLoading(false);
    }
  }, [needsDashboard]);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  const hasScanningRepo = Boolean(
    needsDashboard &&
      dashboard?.repositories?.some((rv) => !rv.is_sample && rv.repository.backfill_status === "scanning"),
  );

  useEffect(() => {
    if (!hasScanningRepo) return;
    const timer = window.setInterval(async () => {
      try {
        const dash = await api<Dashboard>("/api/v1/dashboard");
        setDashboard(dash);
      } catch {
        // Ignore transient background poll errors
      }
    }, 2500);
    return () => window.clearInterval(timer);
  }, [hasScanningRepo]);

  const value = useMemo(
    () => ({ session, dashboard, loading, error, toast, refresh, setDashboard, showToast }),
    [session, dashboard, loading, error, toast, refresh, setDashboard, showToast],
  );

  return <WorkspaceContext.Provider value={value}>{children}</WorkspaceContext.Provider>;
}

export function useWorkspace() {
  const ctx = useContext(WorkspaceContext);
  if (!ctx) throw new Error("useWorkspace must be used within WorkspaceProvider");
  return ctx;
}
