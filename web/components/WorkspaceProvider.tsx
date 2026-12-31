"use client";

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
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
  refreshSession: () => Promise<void>;
  setDashboard: (dash: Dashboard) => void;
  showToast: (msg: string) => void;
};

const emptySession: Session = {
  workspaces: [],
  workspace: null,
  verified_email: false,
  credit_pack_size: 0,
  signed_in: false,
  login: "",
  orgs: [],
  billing_configured: false,
  ai_configured: false,
};

const WorkspaceContext = createContext<WorkspaceState | null>(null);

export function WorkspaceProvider({ children }: { children: React.ReactNode }) {
  const path = usePathname();
  const isMarketingOrAuth =
    path === "/" ||
    path === "/login" ||
    path === "/join";
  const needsDashboard = !isMarketingOrAuth;
  const [session, setSession] = useState<Session>(emptySession);
  const [dashboard, setDashboard] = useState<Dashboard | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [toast, setToast] = useState("");
  const activeRefresh = useRef<AbortController | null>(null);
  const refreshedScope = useRef<boolean | null>(null);

  const showToast = useCallback((msg: string) => {
    setToast(msg);
    window.setTimeout(() => setToast(""), 2800);
  }, []);

  const refresh = useCallback(async () => {
    activeRefresh.current?.abort();
    const controller = new AbortController();
    activeRefresh.current = controller;
    let timedOut = false;
    const timer = window.setTimeout(() => {
      timedOut = true;
      controller.abort();
    }, 8000);
    setLoading(true);
    setError("");
    setDashboard(null);
    try {
      const nextSession = await api<Session>("/api/v1/session", {
        signal: controller.signal,
      });
      window.clearTimeout(timer);
      if (controller.signal.aborted) return;
      setSession(nextSession);
      if (!needsDashboard) return;
      if (!nextSession.signed_in || !nextSession.workspace) {
        setDashboard({
          realized_monthly_usd: 0,
          pending_monthly_usd: 0,
          pending_mins_saved: 0,
          repo_count: 0,
          repositories: [],
          findings: [],
          prs: [],
          realized_savings: [],
        });
        return;
      }
      const dash = await api<Dashboard>("/api/v1/dashboard", {
        signal: controller.signal,
      });
      if (!controller.signal.aborted) setDashboard(dash);
    } catch (err) {
      if (
        activeRefresh.current === controller &&
        (!controller.signal.aborted || timedOut)
      ) {
        setError(
          timedOut
            ? "Session request timed out"
            : err instanceof Error
              ? err.message
              : "Could not load repositories",
        );
      }
    } finally {
      window.clearTimeout(timer);
      if (activeRefresh.current === controller) {
        activeRefresh.current = null;
        setLoading(false);
      }
    }
  }, [needsDashboard]);

  const refreshSession = useCallback(async () => {
    setSession(await api<Session>("/api/v1/session"));
  }, []);

  useEffect(() => {
    const onRefresh = () => {
      void refreshSession();
    };
    window.addEventListener("workspace:refresh", onRefresh);
    return () => window.removeEventListener("workspace:refresh", onRefresh);
  }, [refreshSession]);

  useEffect(() => {
    if (refreshedScope.current !== needsDashboard) {
      refreshedScope.current = needsDashboard;
      void refresh();
    }
    return () => {
      const pending = activeRefresh.current;
      if (pending) {
        activeRefresh.current = null;
        refreshedScope.current = null;
        pending.abort();
      }
    };
  }, [refresh, path, needsDashboard]);

  const hasScanningRepo = Boolean(
    needsDashboard &&
    dashboard?.repositories?.some(
      (rv) => rv.repository.backfill_status === "scanning",
    ),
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
    () => ({
      session,
      dashboard,
      loading,
      error,
      toast,
      refresh,
      refreshSession,
      setDashboard,
      showToast,
    }),
    [
      session,
      dashboard,
      loading,
      error,
      toast,
      refresh,
      refreshSession,
      setDashboard,
      showToast,
    ],
  );

  return (
    <WorkspaceContext.Provider value={value}>
      {children}
    </WorkspaceContext.Provider>
  );
}

export function useWorkspace() {
  const ctx = useContext(WorkspaceContext);
  if (!ctx)
    throw new Error("useWorkspace must be used within WorkspaceProvider");
  return ctx;
}
