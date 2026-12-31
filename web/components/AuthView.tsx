"use client";
import Link from "next/link";
import { useEffect, useRef, useState } from "react";
import { useRouter } from "next/navigation";
import { ArrowLeft } from "lucide-react";
import { Brand, GitHubMark } from "./Brand";
import { useWorkspace } from "./WorkspaceProvider";
import { startGitHubConnect } from "@/lib/github-connect";

export function AuthView() {
  const { session, loading, error: connectionError, refresh } = useWorkspace();
  const router = useRouter();
  const [error, setError] = useState("");
  const [localCallback, setLocalCallback] = useState("");
  const [copyStatus, setCopyStatus] = useState("");
  const callbackInput = useRef<HTMLInputElement>(null);
  useEffect(() => {
    if (
      ["localhost", "127.0.0.1", "[::1]"].includes(window.location.hostname)
    ) {
      setLocalCallback(window.location.origin + "/auth/github/callback");
    }
  }, []);
  useEffect(() => {
    if (!loading && session.signed_in)
      router.replace(
        sessionStorage.getItem("trimci_join_token") ? "/join" : "/app",
      );
  }, [loading, session.signed_in, router]);
  const localURL = localCallback ? new URL(localCallback) : null;
  const localPort =
    localURL?.port || (localURL?.protocol === "https:" ? "443" : "80");
  const setupCommand =
    localPort === "3000"
      ? "make setup-github"
      : `make setup-github WEB_PORT=${localPort}`;
  async function copyCallback() {
    try {
      await navigator.clipboard.writeText(localCallback);
      setCopyStatus("Callback copied.");
    } catch {
      callbackInput.current?.focus();
      callbackInput.current?.select();
      setCopyStatus("Select and copy the callback URL.");
    }
  }
  async function signIn() {
    try {
      await startGitHubConnect(session, "login");
    } catch (e) {
      setError(
        e instanceof Error ? e.message : "GitHub sign-in is unavailable.",
      );
    }
  }
  return (
    <div className="auth-page">
      <div className="auth-scenery" aria-hidden="true" />
      <header className="auth-mast">
        <Brand />
        <Link href="/" className="auth-home-btn">
          <ArrowLeft size={15} /> Back to home
        </Link>
      </header>
      <main className="auth-stage">
        <div className="auth-frame">
          <section className="auth-card">
            <div className="auth-pill">GitHub sign-in</div>
            <h1>Sign in to TrimCI</h1>
            <p className="auth-lead">
              Continue with GitHub to create or join an organization and work
              with your repositories.
            </p>
            <button
              className={`auth-github-btn${loading ? " is-checking" : ""}`}
              disabled={
                loading || !!connectionError || !session.github_configured
              }
              onClick={() => void signIn()}
            >
              {loading ? (
                "Checking GitHub sign-in…"
              ) : (
                <>
                  <GitHubMark size={20} /> Continue with GitHub
                </>
              )}
            </button>
            {connectionError ? (
              <div className="auth-alert" role="alert">
                Cannot reach the TrimCI API.{" "}
                {localURL ? (
                  <>
                    From the repository root, run <code>make run-server</code>,
                    then{" "}
                  </>
                ) : (
                  <>Contact your administrator or </>
                )}
                <button
                  type="button"
                  className="text-action"
                  onClick={() => void refresh()}
                >
                  Try again
                </button>
                .
              </div>
            ) : !loading && !session.github_configured ? (
              <div className="auth-alert" role="alert">
                GitHub sign-in is not configured.{" "}
                {localURL
                  ? "Complete local setup below, then "
                  : "Contact your administrator or "}
                <button
                  type="button"
                  className="text-action"
                  onClick={() => void refresh()}
                >
                  Check again
                </button>
                .
              </div>
            ) : (
              error && (
                <div className="auth-alert" role="alert">
                  {error}
                </div>
              )
            )}
            {!loading &&
              localURL &&
              !connectionError &&
              !session.github_configured && (
                <div className="auth-local-help">
                  <strong>Local setup</strong>
                  <p>
                    <a
                      href="https://github.com/settings/applications/new"
                      target="_blank"
                      rel="noreferrer"
                    >
                      Register a GitHub OAuth app
                    </a>{" "}
                    with these URLs:
                  </p>
                  <p>
                    Homepage: <code>{localURL.origin}</code>
                  </p>
                  <label
                    className="auth-callback-label"
                    htmlFor="auth-callback-url"
                  >
                    Callback URL
                  </label>
                  <div className="auth-callback-copy">
                    <input
                      ref={callbackInput}
                      id="auth-callback-url"
                      value={localCallback}
                      readOnly
                      onFocus={(event) => event.currentTarget.select()}
                    />
                    <button
                      type="button"
                      onClick={() => void copyCallback()}
                      aria-label="Copy callback URL"
                    >
                      Copy
                    </button>
                  </div>
                  <span className="auth-copy-status" aria-live="polite">
                    {copyStatus}
                  </span>
                  <p>
                    Run <code>{setupCommand}</code> from the repository root,
                    enter the app’s Client ID and secret in the terminal, then
                    click Check again.
                  </p>
                </div>
              )}
          </section>
        </div>
      </main>
    </div>
  );
}
