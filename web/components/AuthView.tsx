"use client";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { FormEvent, Suspense, useEffect, useId, useRef, useState } from "react";
import { ArrowLeft, ArrowRight, Check, Loader2, ShieldCheck } from "lucide-react";
import { Brand, GitHubMark } from "./Brand";
import { useWorkspace } from "./WorkspaceProvider";
import { api } from "@/lib/api";
import { startGitHubConnect } from "@/lib/github-connect";
import type { Session } from "@/lib/types";

const REGISTER_STEPS = [
  {
    step: "1",
    title: "Connect GitHub in one click",
    detail: "No secrets, private keys, or personal tokens to paste.",
  },
  {
    step: "2",
    title: "Check your repositories",
    detail: "Pick the exact repositories where you want TrimCI to run.",
  },
  {
    step: "3",
    title: "Review verified workflow diffs",
    detail: "Read-only audit by default — zero changes pushed without you.",
  },
];

const ERROR_MESSAGES: Record<string, string> = {
  state_expired: "Your GitHub connection prompt expired. Click below to try again.",
  missing_code: "GitHub did not complete authorization. Click below to try again.",
  manifest_exchange_failed: "Could not complete GitHub App setup. Please try connecting again.",
};

export function AuthView({ mode }: { mode: "login" | "register" }) {
  return (
    <Suspense fallback={<AuthViewFallback mode={mode} />}>
      <AuthViewInner mode={mode} />
    </Suspense>
  );
}

function AuthViewInner({ mode }: { mode: "login" | "register" }) {
  const router = useRouter();
  const searchParams = useSearchParams();
  const formId = useId();
  const { session, loading, refresh, showToast } = useWorkspace();

  const [connecting, setConnecting] = useState(false);
  const [error, setError] = useState("");
  const [localLogin, setLocalLogin] = useState("");
  const [localOrg, setLocalOrg] = useState("");
  const [localBusy, setLocalBusy] = useState(false);
  const autoConnectTriggered = useRef(false);

  const isRegister = mode === "register";
  const showOfflineLocal = searchParams.get("mode") === "local" && !session.oauth_required;
  const queryErr = searchParams.get("error") || "";
  const activeError = error || (queryErr ? ERROR_MESSAGES[queryErr] || "Could not sign in with GitHub." : "");

  useEffect(() => {
    if (session.signed_in) {
      router.replace("/app");
    }
  }, [router, session.signed_in]);

  useEffect(() => {
    if (loading || session.signed_in || autoConnectTriggered.current) return;
    if (searchParams.get("connect") === "1") {
      autoConnectTriggered.current = true;
      void handleGitHubClick();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [loading, session.signed_in, searchParams]);

  async function handleGitHubClick() {
    setError("");
    setConnecting(true);
    try {
      await startGitHubConnect(session, isRegister ? "install" : "login");
    } catch (err) {
      setConnecting(false);
      setError(err instanceof Error ? err.message : "Could not connect to GitHub.");
    }
  }

  async function onLocalDevSignIn(e: FormEvent) {
    e.preventDefault();
    setError("");
    setLocalBusy(true);
    try {
      await api<Session>("/auth/dev-login", {
        method: "POST",
        body: JSON.stringify({ login: localLogin.trim(), org: localOrg.trim() }),
      });
      await refresh();
      showToast("Signed in locally");
      router.push("/app");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not sign in");
    } finally {
      setLocalBusy(false);
    }
  }

  return (
    <div className="auth-page">
      <div className="auth-scenery" aria-hidden="true" />

      <header className="auth-mast">
        <Brand />
        <Link href="/" className="auth-home-btn">
          <ArrowLeft size={15} aria-hidden="true" />
          Back to home
        </Link>
      </header>

      <main className="auth-stage">
        <div className="auth-frame">
          <section className="auth-card">
            <div className="auth-pill">
              <span className="auth-pill-dot" aria-hidden="true" />
              {isRegister ? "1-click GitHub install" : "Welcome back"}
            </div>

            <h1>{isRegister ? "Install TrimCI on GitHub" : "Sign in to TrimCI"}</h1>
            <p className="auth-lead">
              {isRegister
                ? "Connect your GitHub account, check the repositories where you want TrimCI to run, and you’re set."
                : "Continue with GitHub to open your connected repositories, workflow diffs, and savings ledger."}
            </p>

            <div className="auth-cta-wrap">
              <button
                type="button"
                className="auth-github-btn"
                onClick={() => void handleGitHubClick()}
                disabled={connecting}
              >
                {connecting ? (
                  <>
                    <Loader2 size={19} className="auth-spin" aria-hidden="true" />
                    Connecting to GitHub…
                  </>
                ) : (
                  <>
                    <GitHubMark size={20} />
                    {isRegister ? "Connect GitHub & choose repos" : "Continue with GitHub"}
                  </>
                )}
              </button>

              {activeError ? (
                <div className="auth-alert" role="alert">
                  {activeError}
                </div>
              ) : null}
            </div>

            {isRegister ? (
              <div className="auth-steps-box" aria-label="How GitHub setup works">
                {REGISTER_STEPS.map((item) => (
                  <div key={item.step} className="auth-step-row">
                    <span className="auth-step-check" aria-hidden="true">
                      <Check size={12} strokeWidth={2.6} />
                    </span>
                    <div className="auth-step-text">
                      <strong>{item.title}</strong>
                      <span>{item.detail}</span>
                    </div>
                  </div>
                ))}
              </div>
            ) : (
              <div className="auth-login-notes">
                <div className="auth-trust-row">
                  <ShieldCheck size={16} aria-hidden="true" />
                  <span>No secrets or tokens to paste · Read-only workflow audit by default</span>
                </div>
                <Link href="/audit" className="auth-try-link">
                  Or paste a single YAML file without signing in
                  <ArrowRight size={14} aria-hidden="true" />
                </Link>
              </div>
            )}

            {showOfflineLocal ? (
              <form id={formId} className="auth-offline-box" onSubmit={(e) => void onLocalDevSignIn(e)}>
                <div className="auth-offline-head">
                  <span>Offline local preview</span>
                  <span className="auth-offline-tag">Local</span>
                </div>
                <div className="auth-offline-grid">
                  <input
                    id={`${formId}-login`}
                    type="text"
                    value={localLogin}
                    onChange={(e) => setLocalLogin(e.target.value)}
                    placeholder="github-username"
                    aria-label="GitHub username"
                    required
                  />
                  <input
                    id={`${formId}-org`}
                    type="text"
                    value={localOrg}
                    onChange={(e) => setLocalOrg(e.target.value)}
                    placeholder="org (optional)"
                    aria-label="Organization (optional)"
                  />
                </div>
                <button type="submit" className="auth-offline-btn" disabled={localBusy}>
                  {localBusy ? "Opening…" : "Open offline workspace"}
                </button>
              </form>
            ) : null}

            <div className="auth-footer">
              <span>{isRegister ? "Already connected GitHub?" : "New to TrimCI?"}</span>
              <Link href={isRegister ? "/login" : "/register"}>
                {isRegister ? "Sign in" : "Install on GitHub"}
                <ArrowRight size={14} aria-hidden="true" />
              </Link>
            </div>
          </section>
        </div>
      </main>
    </div>
  );
}

function AuthViewFallback({ mode }: { mode: "login" | "register" }) {
  const isRegister = mode === "register";
  return (
    <div className="auth-page">
      <div className="auth-scenery" aria-hidden="true" />
      <header className="auth-mast">
        <Brand />
        <Link href="/" className="auth-home-btn">
          <ArrowLeft size={15} aria-hidden="true" />
          Back to home
        </Link>
      </header>
      <main className="auth-stage">
        <div className="auth-frame">
          <section className="auth-card">
            <div className="auth-pill">
              <span className="auth-pill-dot" aria-hidden="true" />
              {isRegister ? "1-click GitHub install" : "Welcome back"}
            </div>
            <h1>{isRegister ? "Install TrimCI on GitHub" : "Sign in to TrimCI"}</h1>
            <p className="auth-lead">
              {isRegister
                ? "Connect your GitHub account, check the repositories where you want TrimCI to run, and you’re set."
                : "Continue with GitHub to open your connected repositories, workflow diffs, and savings ledger."}
            </p>
            <div className="auth-cta-wrap">
              <div className="auth-github-btn" aria-hidden="true">
                <GitHubMark size={20} />
                {isRegister ? "Connect GitHub & choose repos" : "Continue with GitHub"}
              </div>
            </div>
          </section>
        </div>
      </main>
    </div>
  );
}
