"use client";
import "../auth-pages.css";
import Link from "next/link";
import { useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import { ArrowLeft } from "lucide-react";
import { Brand } from "@/components/Brand";
import { useWorkspace } from "@/components/WorkspaceProvider";
import { api } from "@/lib/api";
export default function JoinPage() {
  const { session, loading, refreshSession } = useWorkspace();
  const router = useRouter();
  const [token, setToken] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    const t =
      new URLSearchParams(location.hash.slice(1)).get("token") ||
      sessionStorage.getItem("trimci_join_token") ||
      "";
    if (t) {
      sessionStorage.setItem("trimci_join_token", t);
      setToken(t);
      history.replaceState(null, "", "/join");
    }
  }, []);
  async function join() {
    setBusy(true);
    setError("");
    try {
      await api("/api/v1/teams/join", {
        method: "POST",
        body: JSON.stringify({ token }),
      });
      sessionStorage.removeItem("trimci_join_token");
      await refreshSession();
      router.replace("/app");
    } catch (e) {
      setError(e instanceof Error ? e.message : "Could not accept invitation");
    } finally {
      setBusy(false);
    }
  }
  return (
    <main className="auth-page">
      <div className="auth-scenery" aria-hidden="true" />
      <header className="auth-mast">
        <Brand />
        <Link href="/" className="auth-home-btn">
          <ArrowLeft size={15} /> Back to home
        </Link>
      </header>
      <div className="auth-stage">
        <div className="auth-frame">
          <section className="auth-card">
            <div className="auth-pill">Organization invitation</div>
            <h1>Join an organization</h1>
            <p className="auth-lead">
              Accept your invitation to join the workspace.
            </p>
            <div className="auth-cta-wrap">
              {!token ? (
                <p className="auth-alert" role="alert">
                  This invitation link is missing its token.
                </p>
              ) : loading ? (
                <p className="muted">Loading…</p>
              ) : !session.signed_in ? (
                <Link className="auth-github-btn" href="/login">
                  Sign in with GitHub to continue
                </Link>
              ) : (
                <button
                  className="auth-github-btn"
                  disabled={busy}
                  onClick={() => void join()}
                >
                  {busy ? "Joining…" : "Accept invitation"}
                </button>
              )}
            </div>
            {error && (
              <p className="auth-alert" role="alert">
                {error}
              </p>
            )}
            <div className="auth-footer">
              <button
                type="button"
                className="text-action"
                onClick={() => {
                  sessionStorage.removeItem("trimci_join_token");
                  router.replace("/app");
                }}
              >
                Dismiss invitation and continue
              </button>
              {session.signed_in && (
                <form method="post" action="/auth/logout">
                  <button type="submit" className="logout-button">
                    Sign in as another GitHub user
                  </button>
                </form>
              )}
            </div>
          </section>
        </div>
      </div>
    </main>
  );
}
