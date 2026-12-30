import { memo, useDeferredValue, useEffect, useRef, useState } from "react";
import { CheckCircle2, Circle, Columns2, Copy, Loader2, MessageSquare, ShieldCheck, Trash2 } from "lucide-react";
import TrustPrompt from "../../components/TrustPrompt";
import { writeClipboardText } from "../../lib/ui/clipboard";
import { useStore, type ChatMsg } from "../../state/store";
import { ContinueCard, ToolCard } from "./ToolCard";
import { assistantFencedCode, assistantInlineCode, visibleAssistantContent } from "./assistantContent";
import ConversationComposer from "./ConversationComposer";
import { conversationTitle } from "./conversationTitle";

// Minimal, dependency-free, XSS-safe markdown for assistant output: fenced code
// blocks and inline `code` rendered as real elements, everything else as plain
// React text nodes (never raw HTML), so model output can't inject markup.
function renderInline(text: string) {
  return assistantInlineCode(text).map((part, i) =>
    part.code ? (
      <code key={i} className="md-inline">
        {part.text}
      </code>
    ) : (
      <span key={i}>{part.text}</span>
    ),
  );
}

const MAX_INITIAL_MESSAGE_CHARS = 120_000;

const MessageBody = memo(function MessageBody({ content }: { content: string }) {
  const parts = assistantFencedCode(visibleAssistantContent(content));
  return (
    <>
      {parts.map((part, i) => {
        if (part.code) {
          return (
            <pre key={i} className="md-code">
              <code>{part.text}</code>
            </pre>
          );
        }
        return <span key={i}>{renderInline(part.text)}</span>;
      })}
    </>
  );
});

const ChatMessage = memo(function ChatMessage({ message }: { message: ChatMsg }) {
  const setStatus = useStore((s) => s.setStatus);
  const [visibleChars, setVisibleChars] = useState(MAX_INITIAL_MESSAGE_CHARS);
  const limit = message.content.charCodeAt(visibleChars - 1);
  const safeLimit = limit >= 0xd800 && limit <= 0xdbff ? visibleChars - 1 : visibleChars;
  const preview = message.content.length > visibleChars ? message.content.slice(0, safeLimit) : message.content;
  const deferredPreview = useDeferredValue(preview);
  if (message.role === "tool") return message.continuePrompt ? <ContinueCard msg={message} /> : <ToolCard msg={message} />;
  return (
    <div className={`msg msg--${message.role} ${message.error ? "msg--error" : ""}`}>
      <span className="sr-only">{message.role === "user" ? "You" : "Novera"}</span>
      {message.role === "assistant" && message.agentHistoryContext && <p className="msg__context" role="note">
        {message.agentHistoryContext === "interrupted"
          ? "Interrupted run: transcript status is uncertain. Review completed changes before continuing."
          : "Stopped or rolled-back run: not included in later requests. Completed changes may remain."}
      </p>}
      <div className="msg__body">
        {message.role === "assistant" ? <MessageBody content={message.streaming ? deferredPreview : preview} /> : message.content}
        {message.streaming && <span className="msg__cursor">▍</span>}
        {!message.streaming && message.role === "assistant" && message.content.length > visibleChars && (
          <button type="button" className="btn btn--link" onClick={() => setVisibleChars(visibleChars + MAX_INITIAL_MESSAGE_CHARS)}>Show more</button>
        )}
      </div>
      {message.role === "assistant" && !message.streaming && message.content.length > 0 && (
        <button type="button" className="msg__copy" title="Copy message" aria-label="Copy message"
          onClick={() => void writeClipboardText(visibleAssistantContent(message.content))
            .then(() => setStatus("Copied assistant message.", "success"))
            .catch((error: unknown) => setStatus(error instanceof Error ? error.message : String(error), "error"))}>
          <Copy size={12} />
        </button>
      )}
    </div>
  );
});

export default function AssistantPanel({ visible, singlePane }: { visible: boolean; singlePane: boolean }) {
  const chat = useStore((s) => s.chat);
  const chatStreaming = useStore((s) => s.chatStreaming);
  const settingsError = useStore((s) => s.settingsError);
  const agentMode = useStore((s) => s.agentMode);
  const agentPlan = useStore((s) => s.agentPlan);
  const toggleAgentMode = useStore((s) => s.toggleAgentMode);
  const requestClearChat = useStore((s) => s.requestClearChat);
  const openAuditLog = useStore((s) => s.openAuditLog);
  const showWorkspace = useStore((s) => s.showWorkspace);
  const trusted = useStore((s) => s.workspaceTrusted);
  const resetting = useStore((s) => s.conversationResetting || s.taskSwitching);
  const taskId = useStore((s) => s.taskId);
  const hasDraft = useStore((s) => !!s.chatDraft);
  const needsTrust = agentMode && !trusted;
  const pending = chat.some((message) => message.approval === "pending");
  const title = conversationTitle(chat);
  const [streamAnnouncement, setStreamAnnouncement] = useState("");
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const scrollFrame = useRef<number | undefined>(undefined);
  const stickToBottomRef = useRef(true);
  const wasStreamingRef = useRef(false);

  useEffect(() => { stickToBottomRef.current = true; }, [taskId]);

  useEffect(() => {
    if (!visible || !stickToBottomRef.current || scrollFrame.current !== undefined) return;
    scrollFrame.current = requestAnimationFrame(() => {
      scrollFrame.current = undefined;
      const el = scrollRef.current;
      if (!el || !stickToBottomRef.current || !el.clientHeight) return;
      const review = el.querySelector<HTMLElement>('[data-pending="true"]');
      if (review) review.scrollIntoView?.({ block: "nearest" });
      else el.scrollTop = el.scrollHeight;
    });
  }, [chat, agentPlan, visible]);
  useEffect(() => () => {
    if (scrollFrame.current !== undefined) cancelAnimationFrame(scrollFrame.current);
    scrollFrame.current = undefined;
  }, []);

  useEffect(() => {
    if (chatStreaming && !wasStreamingRef.current) setStreamAnnouncement("Assistant response started.");
    if (!chatStreaming && wasStreamingRef.current) setStreamAnnouncement("Assistant response finished.");
    wasStreamingRef.current = chatStreaming;
  }, [chatStreaming]);

  const handleMessagesScroll = () => {
    const el = scrollRef.current;
    if (!el) return;
    stickToBottomRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 24;
  };

  return (
    <div className="assistant">
      <div className="assistant__header">
        <h1 title={title}>{title}</h1>
        <div className="assistant__modes" role="group" aria-label="Conversation mode">
          <button
            className={`assistant__mode ${!agentMode ? "active" : ""}`}
            aria-pressed={!agentMode}
            title="Use Ask messages from this task"
            disabled={chatStreaming || resetting}
            onClick={() => { if (agentMode) toggleAgentMode(); }}
          >
            Ask
          </button>
          <button
            className={`assistant__mode ${agentMode ? "active" : ""}`}
            aria-pressed={agentMode}
            title="Use Agent history from this task"
            disabled={chatStreaming || resetting}
            onClick={() => { if (!agentMode) toggleAgentMode(); }}
          >
            Agent
          </button>
        </div>
        <button className="icon-btn" title="Agent audit log" aria-label="Agent audit log" onClick={() => void openAuditLog()}>
          <ShieldCheck size={15} />
        </button>
        <button className="icon-btn" title="Clear conversation" aria-label="Clear conversation" disabled={(!chat.length && !hasDraft) || resetting} onClick={requestClearChat}>
          <Trash2 size={15} />
        </button>
        {singlePane && (
          <button className="icon-btn" title="Show workspace" aria-label="Show workspace" onClick={showWorkspace}>
            <Columns2 size={16} aria-hidden="true" />
          </button>
        )}
      </div>

      {settingsError && (
        <div id="assistant-settings-error" className="assistant__config-error" role="alert">
          {settingsError}
        </div>
      )}

      <span className="sr-only" role="status" aria-live="polite">{streamAnnouncement}</span>
      {pending && <div className="assistant__approval-notice">
        <span role="status">An agent action is waiting for your review.</span>
        <button type="button" className="btn btn--link" onClick={() => {
          const review = scrollRef.current?.querySelector<HTMLElement>('[data-pending="true"]');
          review?.scrollIntoView?.({ block: "nearest" });
          review?.focus({ preventScroll: true });
        }}>Review action</button>
      </div>}
      <div className="assistant__messages" ref={scrollRef} aria-busy={chatStreaming} onScroll={handleMessagesScroll}>
        {needsTrust && <TrustPrompt feature="Agent" />}
        {!needsTrust && chat.length === 0 && (
          <div className="assistant__empty">
            <span className="assistant__empty-icon"><MessageSquare size={22} aria-hidden="true" /></span>
            <h3>Start a task</h3>
            {agentMode
              ? "Agent can read workspace files and send content to your provider. Writes and commands require approval."
              : "Ask a question or attach an open text file to your next message."}
          </div>
        )}
        {chat.map((message) => <ChatMessage key={message.id} message={message} />)}
        {agentMode && agentPlan.length > 0 && (
          <div className="assistant__plan">
            <div className="assistant__plan-title">
              Plan
              <span className="assistant__plan-count">
                {agentPlan.filter((s) => s.status === "done").length}/{agentPlan.length}
              </span>
            </div>
            <ul className="plan">
              {agentPlan.map((step, i) => (
                <li key={i} className={`plan__step plan__step--${step.status}`}>
                  <span className="plan__icon">
                    {step.status === "done" ? (
                      <CheckCircle2 size={14} />
                    ) : step.status === "in_progress" ? (
                      <Loader2 size={14} className="spin" />
                    ) : (
                      <Circle size={14} />
                    )}
                  </span>
                  <span className="plan__text">{step.title}</span>
                </li>
              ))}
            </ul>
          </div>
        )}
      </div>
      <ConversationComposer key={taskId} pending={pending} onSend={() => { stickToBottomRef.current = true; }} />
    </div>
  );
}
