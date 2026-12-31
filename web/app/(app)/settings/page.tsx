"use client";
import Link from "next/link";
import { useCallback, useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import { Check, Loader2, RefreshCw, Sparkles, Zap } from "lucide-react";
import { useWorkspace } from "@/components/WorkspaceProvider";
import { api } from "@/lib/api";
import type { AISettings, AITestResult } from "@/lib/types";

type Role = "owner" | "admin" | "member" | "viewer";
type Manage = {
  members: { id: number; login: string; role: Role }[];
  invites: {
    id: string;
    email: string;
    role: Role;
    expires_at: string;
    status: string;
  }[];
  email_configured: boolean;
};

export default function SettingsPage() {
  const { session, refresh, refreshSession } = useWorkspace();
  const router = useRouter();
  const [data, setData] = useState<Manage | null>(null);
  const [error, setError] = useState("");
  const [note, setNote] = useState("");
  const [inviteURL, setInviteURL] = useState("");
  const [email, setEmail] = useState("");
  const [role, setRole] = useState<Role>("member");
  const [name, setName] = useState("");

  // Dynamic model selection state (provider & credentials are operator-managed on the server)
  const [aiSaved, setAISaved] = useState<AISettings | null>(null);
  const [aiModel, setAIModel] = useState("deepseek-v4.1-flash-1017");
  const [aiEffort, setAIEffort] = useState("low");
  const [aiModels, setAIModels] = useState<string[]>([]);
  const [aiBusy, setAIBusy] = useState<"" | "save" | "test" | "models">("");
  const [aiError, setAIError] = useState("");
  const [aiNotice, setAINotice] = useState("");
  const [aiTest, setAITest] = useState<AITestResult | null>(null);

  const canManage =
    session.workspace?.role === "owner" || session.workspace?.role === "admin";
  const owner = session.workspace?.role === "owner";

  const applyAISettings = useCallback((cfg: AISettings) => {
    setAISaved(cfg);
    if (cfg.model) setAIModel(cfg.model);
    setAIEffort(cfg.reasoning_effort ?? "low");
  }, []);

  const load = useCallback(async () => {
    if (!canManage) return;
    try {
      const [manageRes, aiRes] = await Promise.all([
        api<Manage>("/api/v1/teams/manage"),
        api<AISettings>("/api/v1/settings/ai"),
      ]);
      setData(manageRes);
      applyAISettings(aiRes);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Could not load organization");
    }
  }, [canManage, applyAISettings]);

  useEffect(() => {
    void load();
  }, [load, session.workspace?.id]);

  async function saveAI(e: React.FormEvent) {
    e.preventDefault();
    setAIError("");
    setAINotice("");
    setAIBusy("save");
    try {
      const updated = await api<AISettings>("/api/v1/settings/ai", {
        method: "POST",
        body: JSON.stringify({
          model: aiModel.trim(),
          reasoning_effort: aiEffort,
        }),
      });
      applyAISettings(updated);
      setAINotice(`Active model set to ${updated.model}.`);
      await refreshSession();
    } catch (err) {
      setAIError(
        err instanceof Error ? err.message : "Could not update AI model",
      );
    } finally {
      setAIBusy("");
    }
  }

  async function testAI() {
    setAIError("");
    setAINotice("");
    setAITest(null);
    setAIBusy("test");
    try {
      const res = await api<AITestResult>("/api/v1/settings/ai/test", {
        method: "POST",
        body: JSON.stringify({
          model: aiModel.trim(),
          reasoning_effort: aiEffort,
        }),
      });
      setAITest(res);
      if (res.available_models?.length) {
        setAIModels(res.available_models);
      }
    } catch (err) {
      setAIError(
        err instanceof Error ? err.message : "Could not test AI model",
      );
    } finally {
      setAIBusy("");
    }
  }

  async function fetchModels() {
    setAIError("");
    setAINotice("");
    setAIBusy("models");
    try {
      const res = await api<{ models: string[] }>(
        "/api/v1/settings/ai/models",
        {
          method: "POST",
          body: JSON.stringify({}),
        },
      );
      setAIModels(res.models || []);
      if (!res.models?.length) {
        setAINotice("No models listed. You can still enter any model ID.");
      }
    } catch (err) {
      setAIError(
        err instanceof Error ? err.message : "Could not load available models",
      );
    } finally {
      setAIBusy("");
    }
  }

  async function action(path: string, body: object) {
    setError("");
    setNote("");
    try {
      const result = await api<{ url?: string; emailed?: boolean }>(path, {
        method: "POST",
        body: JSON.stringify(body),
      });
      if (path.endsWith("/revoke")) setInviteURL("");
      if (result.url) {
        setInviteURL(result.url);
        setNote(
          result.emailed
            ? "Invitation emailed. You can also copy the link below."
            : "Copy the invitation link below and share it securely.",
        );
      }
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Request failed");
    }
  }
  async function create(e: React.FormEvent) {
    e.preventDefault();
    try {
      await api("/api/v1/teams/create", {
        method: "POST",
        body: JSON.stringify({ name: name.trim() }),
      });
      await refresh();
      router.push("/app");
    } catch (e) {
      setError(
        e instanceof Error ? e.message : "Could not create organization",
      );
    }
  }
  async function checkout() {
    try {
      const result = await api<{ url: string }>("/api/v1/billing/checkout", {
        method: "POST",
        body: JSON.stringify({ plan: "credits" }),
      });
      if (result.url) location.assign(result.url);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Could not start checkout");
    }
  }
  async function copy() {
    try {
      await navigator.clipboard.writeText(inviteURL);
      setNote("Invitation link copied.");
    } catch {
      setNote("Select and copy the invitation link below.");
    }
  }

  return (
    <>
      <header className="page-bar">
        <h1>Organization settings</h1>
        <p className="summary">
          Manage your team, AI model, repositories and credits.
        </p>
      </header>
      <div
        className={`page-body settings-layout${canManage ? "" : " settings-no-members"}`}
      >
        {!canManage && error && (
          <p className="add-error settings-banner" role="alert">
            {error}
          </p>
        )}
        {note && (
          <p className="notice settings-banner" role="status">
            {note}
          </p>
        )}

        <div className="settings-main">
          {canManage ? (
            <>
              <section
                className="card settings-card settings-ai-card"
                id="ai"
              >
                <div className="ai-card-head">
                  <div>
                    <h2>
                      <Sparkles size={16} />
                      AI model
                    </h2>
                    <p>
                      Choose which model powers AI workflow reviews and the
                      finding assistant.
                    </p>
                  </div>
                  <span
                    className={`ai-status-pill${aiSaved?.configured ? " is-live" : ""}`}
                  >
                    {aiSaved?.configured
                      ? `Active · ${aiSaved.model}`
                      : "Unavailable"}
                  </span>
                </div>

                {aiError && (
                  <p className="add-error" role="alert">
                    {aiError}
                  </p>
                )}
                {aiNotice && (
                  <p className="ai-inline-notice" role="status">
                    <Check size={14} />
                    {aiNotice}
                  </p>
                )}

                {aiSaved && !aiSaved.configured ? (
                  <p className="settings-hint">
                    AI is not enabled on this TrimCI server yet.
                  </p>
                ) : (
                  <form className="ai-settings-form" onSubmit={saveAI}>
                    <div className="ai-settings-grid">
                      <div className="ai-field ai-field-full">
                        <label htmlFor="ai-model">Model</label>
                        <div className="ai-model-row">
                          <input
                            id="ai-model"
                            className="input"
                            list="ai-model-suggestions"
                            required
                            placeholder="deepseek-v4.1-flash-1017"
                            value={aiModel}
                            disabled={aiBusy !== ""}
                            onChange={(e) => {
                              setAIModel(e.target.value);
                              setAITest(null);
                            }}
                          />
                          <datalist id="ai-model-suggestions">
                            {aiModels.map((m) => (
                              <option key={m} value={m} />
                            ))}
                          </datalist>
                          <button
                            type="button"
                            className="btn"
                            disabled={aiBusy !== ""}
                            onClick={() => void fetchModels()}
                          >
                            {aiBusy === "models" ? (
                              <Loader2 size={14} className="spin-icon" />
                            ) : (
                              <RefreshCw size={14} />
                            )}
                            Fetch models
                          </button>
                        </div>
                        {aiModels.length > 0 && (
                          <div className="ai-model-pills">
                            <span>Available models:</span>
                            {aiModels.slice(0, 12).map((m) => (
                              <button
                                key={m}
                                type="button"
                                className={`ai-model-pill${aiModel === m ? " is-selected" : ""}`}
                                onClick={() => {
                                  setAIModel(m);
                                  setAITest(null);
                                }}
                              >
                                {m}
                              </button>
                            ))}
                          </div>
                        )}
                      </div>

                      <div className="ai-field">
                        <label htmlFor="ai-effort">Reasoning effort</label>
                        <select
                          id="ai-effort"
                          className="input"
                          value={aiEffort}
                          disabled={aiBusy !== ""}
                          onChange={(e) => setAIEffort(e.target.value)}
                        >
                          <option value="low">Low (fast)</option>
                          <option value="medium">Medium</option>
                          <option value="high">High</option>
                          <option value="">Default</option>
                        </select>
                      </div>
                    </div>

                    {aiTest && (
                      <div
                        className={`ai-test-result${aiTest.ok ? " is-ok" : " is-fail"}`}
                        role="status"
                      >
                        <div className="ai-test-head">
                          <strong>
                            {aiTest.ok
                              ? `Connected to ${aiTest.model}`
                              : `Model test failed for ${aiTest.model}`}
                          </strong>
                          <span>{aiTest.latency_ms} ms</span>
                        </div>
                        <p>
                          {aiTest.ok
                            ? `Reply: "${aiTest.reply || "OK"}"`
                            : aiTest.error}
                        </p>
                      </div>
                    )}

                    <div className="actions-row settings-card-actions">
                      <button
                        type="submit"
                        className="btn btn-primary"
                        disabled={aiBusy !== "" || !aiModel.trim()}
                      >
                        {aiBusy === "save" ? "Saving…" : "Save model"}
                      </button>
                      <button
                        type="button"
                        className="btn"
                        disabled={aiBusy !== "" || !aiModel.trim()}
                        onClick={() => void testAI()}
                      >
                        {aiBusy === "test" ? (
                          <Loader2 size={14} className="spin-icon" />
                        ) : (
                          <Zap size={14} />
                        )}
                        {aiBusy === "test" ? "Testing…" : "Test model"}
                      </button>
                    </div>
                  </form>
                )}
              </section>

              <section className="card settings-card settings-members">
                <h2>Members and invitations</h2>
                {error && (
                  <p className="add-error" role="alert">
                    {error}
                  </p>
                )}
                <p>
                  {owner
                    ? "Owners can manage admins and other members."
                    : "Admins can invite and manage members and viewers."}
                </p>
                <form
                  className="settings-form settings-invite"
                  onSubmit={(e) => {
                    e.preventDefault();
                    void action("/api/v1/teams/invite", { email, role });
                  }}
                >
                  <label htmlFor="invite-email">Email address</label>
                  <input
                    id="invite-email"
                    className="input"
                    type="email"
                    placeholder="teammate@company.com"
                    required
                    value={email}
                    onChange={(e) => setEmail(e.target.value)}
                  />
                  <label htmlFor="invite-role">Role</label>
                  <select
                    id="invite-role"
                    className="input"
                    value={role}
                    onChange={(e) => setRole(e.target.value as Role)}
                  >
                    {owner && <option value="admin">Admin</option>}
                    <option value="member">Member</option>
                    <option value="viewer">Viewer</option>
                  </select>
                  <button className="btn btn-primary">Invite</button>
                </form>
                {data && !data.email_configured && (
                  <p className="settings-hint">
                    Invitation email is not configured. Copy the link to share
                    it.
                  </p>
                )}
                {inviteURL && (
                  <div className="settings-invite-link">
                    <label htmlFor="invite-link">Invitation link</label>
                    <div className="settings-invite-link-row">
                      <input
                        id="invite-link"
                        className="input"
                        readOnly
                        value={inviteURL}
                        onFocus={(e) => e.currentTarget.select()}
                      />
                      <button
                        type="button"
                        className="btn"
                        onClick={() => void copy()}
                      >
                        Copy link
                      </button>
                    </div>
                  </div>
                )}
                <h3>Members</h3>
                <div className="settings-list">
                  {data?.members?.map((m) => (
                    <div className="settings-member-row" key={m.id}>
                      <strong>@{m.login}</strong>
                      {(m.role === "owner" ||
                        (!owner && m.role === "admin")) && (
                        <span className="member-role">{m.role}</span>
                      )}
                      {m.role !== "owner" && (owner || m.role !== "admin") && (
                        <div className="settings-row-actions">
                          <select
                            className="input"
                            aria-label={`Role for ${m.login}`}
                            value={m.role}
                            onChange={(e) =>
                              void action("/api/v1/teams/member", {
                                id: m.id,
                                role: e.target.value,
                              })
                            }
                          >
                            {owner && <option value="admin">Admin</option>}
                            <option value="member">Member</option>
                            <option value="viewer">Viewer</option>
                          </select>
                          <button
                            type="button"
                            className="btn"
                            onClick={() =>
                              void action("/api/v1/teams/member", {
                                id: m.id,
                                role: "remove",
                              })
                            }
                          >
                            Remove
                          </button>
                        </div>
                      )}
                    </div>
                  ))}
                </div>
                <h3>Invitations</h3>
                {data?.invites?.length ? (
                  <div className="settings-list">
                    {data.invites.map((i) => (
                      <div
                        className="settings-member-row settings-invite-row"
                        key={i.id}
                      >
                        <span className="settings-invite-meta">
                          <strong>{i.email}</strong> · {i.role} · {i.status} ·
                          expires {new Date(i.expires_at).toLocaleDateString()}
                        </span>
                        {(owner || i.role !== "admin") &&
                          (i.status === "pending" ||
                            i.status === "expired") && (
                            <div className="settings-row-actions">
                              <button
                                type="button"
                                className="btn btn-sm"
                                onClick={() =>
                                  void action("/api/v1/teams/resend", {
                                    id: i.id,
                                  })
                                }
                              >
                                Resend / renew link
                              </button>
                              {i.status === "pending" && (
                                <button
                                  type="button"
                                  className="btn btn-sm"
                                  onClick={() =>
                                    void action("/api/v1/teams/revoke", {
                                      id: i.id,
                                    })
                                  }
                                >
                                  Revoke
                                </button>
                              )}
                            </div>
                          )}
                      </div>
                    ))}
                  </div>
                ) : (
                  <p className="settings-empty-note">No pending invitations.</p>
                )}
              </section>
            </>
          ) : (
            <>
              <section
                className="card settings-card settings-ai-card"
                id="ai"
              >
                <h2>
                  <Sparkles size={16} />
                  AI model
                </h2>
                <p>
                  {session.ai_configured ? (
                    <>
                      Active model:{" "}
                      <code>{session.ai_model || "configured"}</code>.
                      Organization owners and admins can switch models.
                    </>
                  ) : (
                    "AI is currently unavailable on this server."
                  )}
                </p>
              </section>
              <section
                className="card settings-card settings-credits"
                id="billing"
              >
                <h2>Credits</h2>
                <p>
                  <strong>{session.workspace?.credits ?? 0}</strong> credits
                  available. Workflow reviews and finding assistant replies use
                  one credit each; an initial repository scan uses one credit
                  per repository. Eligible pull request guardrail checks for
                  changed workflow files use one credit each. Organization
                  settings and observations are free.
                </p>
                <div className="actions-row settings-card-actions">
                  <button
                    type="button"
                    className="btn"
                    onClick={() => void refreshSession()}
                  >
                    Refresh balance
                  </button>
                </div>
              </section>
            </>
          )}
        </div>

        <div className="settings-rail">
          {canManage && (
            <section
              className="card settings-card settings-credits"
              id="billing"
            >
              <h2>Credits</h2>
              <p>
                <strong>{session.workspace?.credits ?? 0}</strong> credits
                available. Workflow reviews and finding assistant replies use
                one credit each; an initial repository scan uses one credit per
                repository. Eligible pull request guardrail checks for changed
                workflow files use one credit each. Organization settings and
                observations are free.
              </p>
              {!session.billing_configured && (
                <p className="settings-hint">
                  Credit purchases are currently unavailable.
                </p>
              )}
              <div className="actions-row settings-card-actions">
                {session.billing_configured && (
                  <button
                    type="button"
                    className="btn btn-primary"
                    onClick={() => void checkout()}
                  >
                    Buy {session.credit_pack_size || ""} credits
                  </button>
                )}
                <button
                  type="button"
                  className="btn"
                  onClick={() => void refreshSession()}
                >
                  Refresh balance
                </button>
              </div>
            </section>
          )}
          <section className="card settings-card settings-repos">
            <h2>GitHub repositories</h2>
            <p>Choose which repositories to scan in this organization.</p>
            {canManage && (
              <div className="actions-row settings-card-actions">
                <Link className="btn" href="/app?select_repos=1">
                  Select repositories
                </Link>
              </div>
            )}
          </section>
          <section className="card settings-card settings-organization">
            <h2>{session.workspace?.name}</h2>
            <p>
              Signed in as @{session.login} · {session.workspace?.role}
            </p>
            {!session.verified_email && (
              <p className="settings-hint">
                Verify your GitHub email to accept invitations.
              </p>
            )}
            <form className="settings-form" onSubmit={create}>
              <label htmlFor="new-org">Create another organization</label>
              <input
                className="input"
                id="new-org"
                placeholder="Organization name"
                value={name}
                onChange={(e) => setName(e.target.value)}
                required
              />
              <button className="btn">Create organization</button>
            </form>
          </section>
        </div>
      </div>
    </>
  );
}
