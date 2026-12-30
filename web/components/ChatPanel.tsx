"use client";

import { FormEvent, useEffect, useRef, useState } from "react";
import { ArrowUp, FileText, MessageSquare } from "lucide-react";
import { AnimatePresence, motion } from "motion/react";
import { api } from "@/lib/api";

type ChatMessage = {
  id: string;
  role: "user" | "assistant";
  text: string;
};

const STARTERS = [
  "Why does this save money?",
  "What changes in the workflow?",
  "Is this safe to merge?",
];

export function ChatPanel({
  findingId,
  onError,
}: {
  findingId: string;
  onError: (msg: string) => void;
}) {
  const [messages, setMessages] = useState<ChatMessage[]>([]);
  const [question, setQuestion] = useState("");
  const [busy, setBusy] = useState(false);
  const threadRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const el = threadRef.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [messages, busy]);

  async function explain() {
    setBusy(true);
    try {
      const data = await api<{ answer: string }>("/api/v1/findings/explain", {
        method: "POST",
        body: JSON.stringify({ finding_id: findingId, question: "" }),
      });
      setMessages((prev) => [
        ...prev,
        { id: `explain-${Date.now()}`, role: "assistant", text: data.answer || "No explanation was returned." },
      ]);
    } catch (err) {
      onError(err instanceof Error ? err.message : "Could not explain this change");
    } finally {
      setBusy(false);
    }
  }

  async function send(text: string) {
    const next = text.trim();
    if (!next || busy) return;
    setQuestion("");
    setMessages((prev) => [...prev, { id: `user-${Date.now()}`, role: "user", text: next }]);
    setBusy(true);
    try {
      const data = await api<{ answer: string }>("/api/v1/chat", {
        method: "POST",
        body: JSON.stringify({ finding_id: findingId, question: next }),
      });
      setMessages((prev) => [
        ...prev,
        { id: `assistant-${Date.now()}`, role: "assistant", text: data.answer || "No answer was returned." },
      ]);
    } catch (err) {
      onError(err instanceof Error ? err.message : "Could not answer that question");
    } finally {
      setBusy(false);
    }
  }

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    void send(question);
  }

  return (
    <section className="chat-panel" aria-label="Ask about this change">
      <header className="chat-head">
        <div className="chat-head-copy">
          <span className="chat-icon-box" aria-hidden="true">
            <MessageSquare size={14} />
          </span>
          <div>
            <strong>Finding assistant</strong>
            <p>Explain the diff or check merge safety.</p>
          </div>
        </div>
        <button type="button" className="btn btn-sm" disabled={busy} onClick={() => void explain()}>
          <FileText size={13} aria-hidden="true" />
          Explain
        </button>
      </header>
      <div className="chat-thread" ref={threadRef}>
        {!messages.length && !busy ? (
          <div className="chat-empty">
            <p>Ask why this change exists, what it edits, or whether it affects required status checks.</p>
            <div className="chat-starters">
              {STARTERS.map((item) => (
                <motion.button
                  key={item}
                  type="button"
                  className="chat-starter"
                  disabled={busy}
                  whileHover={{ x: 2 }}
                  whileTap={{ scale: 0.98 }}
                  onClick={() => void send(item)}
                >
                  {item}
                </motion.button>
              ))}
            </div>
          </div>
        ) : null}
        <AnimatePresence initial={false}>
          {messages.map((msg) => (
            <motion.div
              key={msg.id}
              className={`chat-msg chat-msg-${msg.role}`}
              initial={{ opacity: 0, y: 8, scale: 0.98 }}
              animate={{ opacity: 1, y: 0, scale: 1 }}
              transition={{ duration: 0.22, ease: [0.16, 1, 0.3, 1] }}
            >
              <span className="chat-role">{msg.role === "user" ? "You" : "TrimCI"}</span>
              <p>{msg.text}</p>
            </motion.div>
          ))}
        </AnimatePresence>
        {busy ? (
          <motion.div
            className="chat-msg chat-msg-assistant"
            initial={{ opacity: 0, y: 6 }}
            animate={{ opacity: 1, y: 0 }}
          >
            <span className="chat-role">TrimCI</span>
            <div className="typing-dots" aria-label="Writing a reply">
              <span /><span /><span />
            </div>
          </motion.div>
        ) : null}
      </div>
      <form className="chat-composer" onSubmit={onSubmit}>
        <label className="sr-only" htmlFor="issue-chat-input">Question</label>
        <textarea
          id="issue-chat-input"
          className="chat-input"
          rows={2}
          value={question}
          placeholder="Ask a follow-up about this diff..."
          onChange={(e) => setQuestion(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && !e.shiftKey) {
              e.preventDefault();
              void send(question);
            }
          }}
        />
        <button className="btn btn-primary chat-send" type="submit" disabled={busy || !question.trim()} aria-label="Send">
          <ArrowUp size={15} aria-hidden="true" />
        </button>
      </form>
    </section>
  );
}
