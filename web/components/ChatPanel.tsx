"use client";

import { FormEvent, Fragment, useEffect, useRef, useState } from "react";
import Link from "next/link";
import {
  ArrowUp,
  Check,
  Copy,
  RotateCcw,
  Sparkles,
  Wand2,
} from "lucide-react";
import { AnimatePresence, motion } from "motion/react";
import { api } from "@/lib/api";
import { useWorkspace } from "./WorkspaceProvider";

type ChatMessage = {
  id: string;
  role: "user" | "assistant";
  text: string;
  model?: string;
};

type ModelsResponse = {
  configured: boolean;
  default_model: string;
  models: string[];
};

const STARTERS = [
  "Explain this diff & real impact",
  "Is this safe for branch protection?",
  "What industry-standard checks should I add?",
  "Suggest an alternative YAML edit",
];

const MODEL_STORAGE_KEY = "trimci_selected_ai_model";

function renderInline(text: string) {
  const tokens = text.split(/(\*\*[^*]+\*\*|`[^`]+`)/g);
  return tokens.map((tok, i) => {
    if (tok.startsWith("**") && tok.endsWith("**") && tok.length > 4) {
      return <strong key={i}>{tok.slice(2, -2)}</strong>;
    }
    if (tok.startsWith("`") && tok.endsWith("`") && tok.length > 2) {
      return (
        <code key={i} className="chat-inline-code">
          {tok.slice(1, -1)}
        </code>
      );
    }
    return <Fragment key={i}>{tok}</Fragment>;
  });
}

function CodeBlock({ lang, code }: { lang: string; code: string }) {
  const [copied, setCopied] = useState(false);
  function copyCode() {
    void navigator.clipboard.writeText(code).then(() => {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    });
  }
  return (
    <div className="chat-code-block">
      <div className="chat-code-head">
        <span>{lang || "yaml"}</span>
        <button type="button" onClick={copyCode}>
          {copied ? <Check size={12} /> : <Copy size={12} />}
          {copied ? "Copied" : "Copy"}
        </button>
      </div>
      <pre>
        <code>{code}</code>
      </pre>
    </div>
  );
}

function FormattedReply({ text }: { text: string }) {
  const segments = text.split(/```([a-zA-Z0-9_-]*)\n([\s\S]*?)```/g);
  const blocks: React.ReactNode[] = [];
  for (let i = 0; i < segments.length; i++) {
    if (i % 3 === 1) {
      const lang = segments[i];
      const code = (segments[i + 1] || "").replace(/\n$/, "");
      blocks.push(<CodeBlock key={`code-${i}`} lang={lang} code={code} />);
      i++;
      continue;
    }
    const chunk = segments[i];
    if (!chunk.trim()) continue;
    const lines = chunk.trim().split("\n");
    let listItems: string[] = [];
    const flushList = (key: string) => {
      if (!listItems.length) return;
      blocks.push(
        <ul key={key} className="chat-md-list">
          {listItems.map((item, idx) => (
            <li key={idx}>{renderInline(item)}</li>
          ))}
        </ul>,
      );
      listItems = [];
    };
    lines.forEach((rawLine, lineIdx) => {
      const line = rawLine.trim();
      if (!line) {
        flushList(`list-${i}-${lineIdx}`);
        return;
      }
      const bullet = /^[-*•]\s+(.*)$/.exec(line) || /^\d+\.\s+(.*)$/.exec(line);
      if (bullet) {
        listItems.push(bullet[1]);
        return;
      }
      flushList(`list-${i}-${lineIdx}`);
      const heading = /^#{1,3}\s+(.*)$/.exec(line);
      if (heading) {
        blocks.push(
          <h4 key={`h-${i}-${lineIdx}`} className="chat-md-heading">
            {renderInline(heading[1])}
          </h4>,
        );
      } else {
        blocks.push(
          <p key={`p-${i}-${lineIdx}`} className="chat-md-p">
            {renderInline(line)}
          </p>,
        );
      }
    });
    flushList(`list-end-${i}`);
  }
  return <div className="chat-md">{blocks}</div>;
}

export function ChatPanel({
  findingId,
  onError,
}: {
  findingId: string;
  onError: (msg: string) => void;
}) {
  const { session } = useWorkspace();
  const canChat =
    session.ai_configured &&
    Boolean(session.workspace) &&
    session.workspace?.role !== "viewer" &&
    (session.workspace?.credits ?? 0) > 0;

  const [messages, setMessages] = useState<ChatMessage[]>([]);
  const [question, setQuestion] = useState("");
  const [busy, setBusy] = useState(false);
  const [models, setModels] = useState<string[]>(() =>
    session.ai_model ? [session.ai_model] : [],
  );
  const [selectedModel, setSelectedModel] = useState<string>(
    () => session.ai_model || "",
  );
  const threadRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!session.ai_configured || !session.workspace) return;
    let active = true;
    void api<ModelsResponse>("/api/v1/ai/models")
      .then((res) => {
        if (!active || !res.configured) return;
        const list = res.models?.length
          ? res.models
          : res.default_model
            ? [res.default_model]
            : [];
        setModels(list);
        let saved = "";
        try {
          saved = window.localStorage.getItem(MODEL_STORAGE_KEY) || "";
        } catch {
          // Ignore storage restrictions
        }
        if (saved && list.includes(saved)) {
          setSelectedModel(saved);
        } else if (res.default_model) {
          setSelectedModel(res.default_model);
        } else if (list[0]) {
          setSelectedModel(list[0]);
        }
      })
      .catch(() => {
        if (!active) return;
        if (session.ai_model) {
          setModels((prev) =>
            prev.length ? prev : [session.ai_model as string],
          );
          setSelectedModel((prev) => prev || session.ai_model || "");
        }
      });
    return () => {
      active = false;
    };
  }, [session.ai_configured, session.ai_model, session.workspace]);

  useEffect(() => {
    const el = threadRef.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [messages, busy]);

  function onModelChange(next: string) {
    setSelectedModel(next);
    try {
      window.localStorage.setItem(MODEL_STORAGE_KEY, next);
    } catch {
      // Ignore storage restrictions
    }
  }

  async function explain() {
    if (!canChat || busy) return;
    setMessages((prev) => [
      ...prev,
      { id: `user-${Date.now()}`, role: "user", text: "Explain this diff" },
    ]);
    setBusy(true);
    try {
      const data = await api<{ answer: string; model?: string }>(
        "/api/v1/findings/explain",
        {
          method: "POST",
          body: JSON.stringify({
            finding_id: findingId,
            question: "",
            ...(selectedModel ? { model: selectedModel } : {}),
          }),
        },
      );
      window.dispatchEvent(new Event("workspace:refresh"));
      setMessages((prev) => [
        ...prev,
        {
          id: `explain-${Date.now()}`,
          role: "assistant",
          text: data.answer || "No explanation was returned.",
          model: data.model || selectedModel,
        },
      ]);
    } catch (err) {
      onError(
        err instanceof Error ? err.message : "Could not explain this change",
      );
    } finally {
      setBusy(false);
    }
  }

  async function send(text: string) {
    const next = text.trim();
    if (!next || busy || !canChat) return;
    setQuestion("");
    setMessages((prev) => [
      ...prev,
      { id: `user-${Date.now()}`, role: "user", text: next },
    ]);
    setBusy(true);
    try {
      const data = await api<{ answer: string; model?: string }>(
        "/api/v1/chat",
        {
          method: "POST",
          body: JSON.stringify({
            finding_id: findingId,
            question: next,
            ...(selectedModel ? { model: selectedModel } : {}),
          }),
        },
      );
      window.dispatchEvent(new Event("workspace:refresh"));
      setMessages((prev) => [
        ...prev,
        {
          id: `assistant-${Date.now()}`,
          role: "assistant",
          text: data.answer || "No answer was returned.",
          model: data.model || selectedModel,
        },
      ]);
    } catch (err) {
      onError(
        err instanceof Error ? err.message : "Could not answer that question",
      );
    } finally {
      setBusy(false);
    }
  }

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    void send(question);
  }

  return (
    <section className="chat-panel" aria-label="AI assistant">
      <header className="chat-head">
        <div className="chat-head-copy">
          <span className="chat-icon-box" aria-hidden="true">
            <Sparkles size={14} />
          </span>
          <div className="chat-head-titles">
            <strong>Assistant</strong>
            <span>Context: this finding &amp; diff</span>
          </div>
        </div>
        <div className="chat-head-actions">
          {messages.length > 0 ? (
            <button
              type="button"
              className="chat-ghost-btn"
              disabled={busy}
              title="Clear thread"
              onClick={() => setMessages([])}
            >
              <RotateCcw size={13} aria-hidden="true" />
              Clear
            </button>
          ) : null}
          <button
            type="button"
            className="chat-ghost-btn is-accent"
            disabled={busy || !canChat}
            onClick={() => void explain()}
          >
            <Wand2 size={13} aria-hidden="true" />
            Explain diff
          </button>
        </div>
      </header>

      {!session.ai_configured && (
        <p className="chat-availability">
          AI is not enabled on this server yet.{" "}
          {session.workspace?.role === "owner" ||
          session.workspace?.role === "admin" ? (
            <Link href="/settings#ai">AI model settings →</Link>
          ) : null}
        </p>
      )}
      {session.ai_configured && session.workspace?.role === "viewer" && (
        <p className="chat-availability">
          Viewers can inspect findings and diffs. Members and admins can use the
          assistant.
        </p>
      )}
      {session.ai_configured &&
        session.workspace?.role !== "viewer" &&
        (session.workspace?.credits ?? 0) <= 0 && (
          <p className="chat-availability">
            No credits remaining.{" "}
            <Link href="/settings#billing">View credits →</Link>
          </p>
        )}

      <div className="chat-thread" ref={threadRef}>
        {!messages.length && !busy ? (
          <div className="chat-empty">
            <div className="chat-empty-icon" aria-hidden="true">
              <Sparkles size={18} />
            </div>
            <h3>Ask anything about this change</h3>
            <p>
              Verify required status checks, inspect industry standards, or ask
              for a tailored YAML revision.
            </p>
            <div className="chat-starters">
              {STARTERS.map((item) => (
                <button
                  key={item}
                  type="button"
                  className="chat-starter"
                  disabled={busy || !canChat}
                  onClick={() => void send(item)}
                >
                  {item}
                </button>
              ))}
            </div>
          </div>
        ) : null}

        <AnimatePresence initial={false}>
          {messages.map((msg) => (
            <motion.div
              key={msg.id}
              className={`chat-msg chat-msg-${msg.role}`}
              initial={{ opacity: 0, y: 6 }}
              animate={{ opacity: 1, y: 0 }}
              transition={{ duration: 0.18, ease: [0.16, 1, 0.3, 1] }}
            >
              {msg.role === "user" ? (
                <div className="chat-user-bubble">{msg.text}</div>
              ) : (
                <div className="chat-assistant-turn">
                  <div className="chat-assistant-meta">
                    <Sparkles size={12} aria-hidden="true" />
                    <span>TrimCI</span>
                    {msg.model ? (
                      <span className="chat-model-badge">{msg.model}</span>
                    ) : null}
                  </div>
                  <FormattedReply text={msg.text} />
                </div>
              )}
            </motion.div>
          ))}
        </AnimatePresence>

        {busy ? (
          <motion.div
            className="chat-msg chat-msg-assistant"
            initial={{ opacity: 0, y: 4 }}
            animate={{ opacity: 1, y: 0 }}
          >
            <div className="chat-assistant-turn">
              <div className="chat-assistant-meta">
                <Sparkles size={12} aria-hidden="true" />
                <span>TrimCI</span>
                {selectedModel ? (
                  <span className="chat-model-badge">{selectedModel}</span>
                ) : null}
              </div>
              <div className="typing-dots" aria-label="Writing a reply">
                <span />
                <span />
                <span />
              </div>
            </div>
          </motion.div>
        ) : null}
      </div>

      <form className="chat-composer-wrap" onSubmit={onSubmit}>
        <div className="chat-composer-box">
          <label className="sr-only" htmlFor="issue-chat-input">
            Ask a question
          </label>
          <textarea
            id="issue-chat-input"
            className="chat-input-clean"
            rows={2}
            disabled={!canChat || busy}
            value={question}
            placeholder="Ask a follow-up or request a YAML revision…"
            onChange={(e) => setQuestion(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !e.shiftKey) {
                e.preventDefault();
                void send(question);
              }
            }}
          />
          <div className="chat-composer-bar">
            {session.ai_configured && models.length > 0 ? (
              <label className="chat-model-pill-wrap">
                <Sparkles size={12} aria-hidden="true" />
                <span className="sr-only">AI model</span>
                <select
                  className="chat-model-pill-select"
                  aria-label="Select AI model"
                  value={selectedModel}
                  disabled={busy}
                  onChange={(e) => onModelChange(e.target.value)}
                >
                  {models.map((m) => (
                    <option key={m} value={m}>
                      {m}
                    </option>
                  ))}
                </select>
              </label>
            ) : (
              <span className="chat-credit-hint">Model unavailable</span>
            )}
            <div className="chat-composer-right">
              <span className="chat-credit-hint">1 credit</span>
              <button
                className="chat-send-circle"
                type="submit"
                disabled={busy || !canChat || !question.trim()}
                aria-label="Send message"
              >
                <ArrowUp size={15} aria-hidden="true" />
              </button>
            </div>
          </div>
        </div>
      </form>
    </section>
  );
}
