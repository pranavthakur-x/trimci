"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { FormEvent, useEffect, useState } from "react";
import { ArrowLeft, ArrowRight, Check, Lock } from "lucide-react";
import { motion } from "motion/react";
import { Brand, GitHubMark } from "./Brand";
import { useWorkspace } from "./WorkspaceProvider";
import { api } from "@/lib/api";
import type { Session } from "@/lib/types";

const STEPS = [
  {
    title: "Read-only audit first",
    copy: "Inspects your workflows and recent GitHub Actions runs before touching any branch.",
  },
  {
    title: "Quiet draft pull requests",
    copy: "Opt-in changes open as drafts so reviewers are never pinged until CI passes.",
  },
  {
    title: "Measured post-merge savings",
    copy: "Compares median job cost before and after merge across your real runs.",
  },
];

export function AuthView({ mode }: { mode: "login" | "register" }) {
  const router = useRouter();
  const { session, refresh, showToast } = useWorkspace();
  const [login, setLogin] = useState("pranav");
  const [org, setOrg] = useState("acme-cloud");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const isRegister = mode === "register";
  const devEnabled = session.dev_login_enabled ?? !session.oauth_required;

  useEffect(() => {
    if (session.signed_in) {
      router.replace("/app");
    }
  }, [router, session.signed_in]);

  async function onDevSignIn(e: FormEvent) {
    e.preventDefault();
    setError("");
    setBusy(true);
    try {
      await api<Session>("/auth/dev-login", {
        method: "POST",
        body: JSON.stringify({ login: login.trim(), org: org.trim() }),
      });
      await refresh();
      showToast(isRegister ? "Local workspace created" : "Signed in");
      router.push("/app");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not sign in");
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="relative min-h-screen overflow-x-hidden bg-linear-to-b from-[#f4fbff] via-[#dff3ff] to-[#ffffff] text-[#101e2d]">
      {/* Subtle Alpine Mountain Scenery matching LandingPage */}
      <div
        aria-hidden="true"
        className="pointer-events-none fixed inset-x-0 bottom-0 h-[34vw] min-h-[260px] bg-[url('/alpine.webp')] bg-cover bg-bottom opacity-65 [mask-image:linear-gradient(to_bottom,transparent,black_28%)]"
      />

      <header className="relative z-10 mx-auto flex h-20 max-w-[1080px] items-center justify-between px-6">
        <Brand />
        <Link
          href="/"
          className="inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-sm font-medium text-[#384c5c] transition-colors hover:bg-white/70 hover:text-[#101e2d]"
        >
          <ArrowLeft size={15} aria-hidden="true" />
          Back to home
        </Link>
      </header>

      <main className="relative z-10 mx-auto grid max-w-[1040px] grid-cols-1 items-center gap-8 px-6 pt-4 pb-20 md:grid-cols-[1.08fr_0.92fr] md:pt-10">
        {/* Frosted Alpine Frame + Elevated White Auth Card */}
        <motion.div
          initial={{ opacity: 0.92, y: 10 }}
          animate={{ opacity: 1, y: 0 }}
          transition={{ duration: 0.28, ease: [0.16, 1, 0.3, 1] }}
          className="rounded-[22px] bg-[#eef8ff]/80 p-1.5 shadow-[0_18px_44px_-16px_rgba(29,52,68,0.22),inset_0_0_0_1px_rgba(255,255,255,0.85)] backdrop-blur-md"
        >
          <section className="rounded-[17px] border border-[#243f5d]/12 bg-white p-7 sm:p-8">
            <div className="mb-1.5 font-mono text-[11px] font-semibold tracking-wider text-[#cd450e]">
              {isRegister ? "GET STARTED" : "WELCOME BACK"}
            </div>
            <h1 className="text-2xl font-semibold tracking-[-0.03em] text-[#101e2d]">
              {isRegister ? "Create your TrimCI workspace" : "Sign in to TrimCI"}
            </h1>
            <p className="mt-2 text-sm leading-relaxed text-[#506070]">
              {isRegister
                ? "Connect GitHub to audit your workflows, preview clean diffs, and track confirmed savings."
                : "Sign in with GitHub to open your repositories, workflow reviews, and savings ledger."}
            </p>

            {/* GitHub OAuth Primary Action */}
            <div className="mt-6">
              {session.oauth_required ? (
                /* eslint-disable-next-line @next/next/no-html-link-for-pages */
                <a
                  href="/auth/github"
                  className="flex h-11 w-full items-center justify-center gap-2.5 rounded-[10px] bg-[#122030] px-4 text-sm font-medium text-white shadow-[inset_0_2px_1px_rgba(255,255,255,0.14),0_2px_4px_rgba(9,24,45,0.12)] transition-all hover:-translate-y-0.5 hover:bg-[#253749]"
                >
                  <GitHubMark size={18} />
                  {isRegister ? "Sign up with GitHub" : "Continue with GitHub"}
                </a>
              ) : (
                <div className="rounded-xl border border-[#dfe5eb] bg-[#f7f9fb] p-3.5 text-xs text-[#506070]">
                  <div className="flex items-center gap-2 font-medium text-[#101e2d]">
                    <GitHubMark size={16} />
                    <span>GitHub OAuth is not configured locally</span>
                  </div>
                  <p className="mt-1 leading-relaxed">
                    Set <code className="rounded bg-white px-1 py-0.5 font-mono text-[#101e2d]">GITHUB_CLIENT_ID</code> and{" "}
                    <code className="rounded bg-white px-1 py-0.5 font-mono text-[#101e2d]">GITHUB_CLIENT_SECRET</code> for production OAuth, or use local sign-in below.
                  </p>
                </div>
              )}
            </div>

            {/* Local Development Sign-In */}
            {devEnabled ? (
              <form onSubmit={(e) => void onDevSignIn(e)} className="mt-6 border-t border-[#e1e6eb] pt-6">
                <div className="mb-3 flex items-center justify-between">
                  <span className="text-xs font-semibold text-[#101e2d]">Local development sign-in</span>
                  <span className="rounded-full border border-[#f7521b]/25 bg-[#f7521b]/10 px-2.5 py-0.5 font-mono text-[10.5px] font-medium text-[#cd450e]">
                    Local only
                  </span>
                </div>

                <div className="flex flex-col gap-3">
                  <div>
                    <label htmlFor="dev-login" className="mb-1 block text-xs font-medium text-[#506070]">
                      GitHub username
                    </label>
                    <input
                      id="dev-login"
                      type="text"
                      value={login}
                      onChange={(e) => setLogin(e.target.value)}
                      placeholder="your-handle"
                      autoComplete="username"
                      required
                      className="h-10 w-full rounded-[9px] border border-[#d6dee6] bg-white px-3 font-mono text-sm text-[#101e2d] shadow-[0_1px_2px_rgba(18,38,58,0.04)] outline-none focus:border-[#327fd8]"
                    />
                  </div>

                  <div>
                    <label htmlFor="dev-org" className="mb-1 block text-xs font-medium text-[#506070]">
                      Organization (optional)
                    </label>
                    <input
                      id="dev-org"
                      type="text"
                      value={org}
                      onChange={(e) => setOrg(e.target.value)}
                      placeholder="acme-cloud"
                      autoComplete="organization"
                      className="h-10 w-full rounded-[9px] border border-[#d6dee6] bg-white px-3 font-mono text-sm text-[#101e2d] shadow-[0_1px_2px_rgba(18,38,58,0.04)] outline-none focus:border-[#327fd8]"
                    />
                  </div>

                  {error ? (
                    <p role="alert" className="text-xs font-medium text-[#b5342d]">
                      {error}
                    </p>
                  ) : null}

                  <button
                    type="submit"
                    disabled={busy}
                    className="mt-1 flex h-11 w-full items-center justify-center gap-2 rounded-[10px] bg-[#f7521b] px-4 text-sm font-semibold text-white shadow-[inset_0_-3px_0_rgba(179,48,24,0.34),0_2px_4px_rgba(80,39,16,0.16)] transition-all hover:-translate-y-0.5 hover:bg-[#e7460c] disabled:opacity-50"
                  >
                    {busy ? "Signing in…" : isRegister ? "Create local workspace" : "Sign in locally"}
                    <ArrowRight size={15} aria-hidden="true" />
                  </button>
                </div>
              </form>
            ) : null}

            <div className="mt-6 flex items-center justify-between border-t border-[#e1e6eb] pt-5 text-xs text-[#506070]">
              <span>{isRegister ? "Already have a workspace?" : "New to TrimCI?"}</span>
              <Link
                href={isRegister ? "/login" : "/register"}
                className="font-semibold text-[#101e2d] underline-offset-4 hover:text-[#cd450e] hover:underline"
              >
                {isRegister ? "Sign in" : "Create an account"}
              </Link>
            </div>
          </section>
        </motion.div>

        {/* Right Side Context Panel */}
        <aside className="flex flex-col gap-5 rounded-[18px] border border-[#243f5d]/12 bg-white/85 p-7 shadow-[0_8px_28px_-14px_rgba(18,38,58,0.14)] backdrop-blur-md">
          <div className="font-mono text-[11px] font-semibold tracking-wider text-[#506070]">WHAT HAPPENS NEXT</div>
          <div className="flex flex-col gap-4">
            {STEPS.map((item) => (
              <div key={item.title} className="flex items-start gap-3">
                <span className="mt-0.5 grid h-5 w-5 shrink-0 place-items-center rounded-full bg-[#def8e9] text-[#0a8055]">
                  <Check size={12} aria-hidden="true" />
                </span>
                <div>
                  <div className="text-sm font-semibold text-[#101e2d]">{item.title}</div>
                  <p className="mt-0.5 text-xs leading-relaxed text-[#506070]">{item.copy}</p>
                </div>
              </div>
            ))}
          </div>

          <div className="mt-1 flex items-center gap-2.5 rounded-xl border border-[#e1e6eb] bg-[#f7f9fb] p-3.5 text-xs text-[#506070]">
            <Lock size={14} className="shrink-0 text-[#101e2d]" aria-hidden="true" />
            <span>TrimCI never stores your source code or job logs on disk. Sessions use signed HTTP-only cookies.</span>
          </div>
        </aside>
      </main>
    </div>
  );
}
