import { useEffect, useState } from "react";
import { ArrowUp, Paperclip, Square, X } from "lucide-react";
import { ASK_CONTEXT_LIMIT, canAttach } from "../../lib/workspace/askContext";
import { useStore, type Tab } from "../../state/store";

function providerOrigin(baseURL: string) {
  try {
    const url = new URL(baseURL);
    if (url.protocol === "https:" || url.protocol === "http:") return url.origin;
  } catch {
    // Do not expose credentials from malformed URLs.
  }
  return "";
}

export default function ConversationComposer({ pending, onSend }: { pending: boolean; onSend: () => void }) {
  const stopping = useStore((s) => s.agentStopping);
  const chatStreaming = useStore((s) => s.chatStreaming);
  const models = useStore((s) => s.models);
  const modelsLoading = useStore((s) => s.modelsLoading);
  const modelsLoaded = useStore((s) => s.modelsLoaded);
  const discoveryFailed = useStore((s) => !!s.modelsError);
  const settings = useStore((s) => s.settings);
  const settingsError = useStore((s) => s.settingsError);
  const workspaceTransitioning = useStore((s) => s.workspaceTransitioning);
  const agentMode = useStore((s) => s.agentMode);
  const sendChat = useStore((s) => s.sendChat);
  const sendAgent = useStore((s) => s.sendAgent);
  const cancelChat = useStore((s) => s.cancelChat);
  const saveLLMConfig = useStore((s) => s.saveLLMConfig);

  const input = useStore((s) => s.chatDraft);
  const setInput = useStore((s) => s.setChatDraft);
  const [attachment, setAttachment] = useState<Tab>();
  const active = useStore((s) => s.tabs.find((tab) => tab.path === s.activePath));
  const openSettings = useStore((s) => s.openSettings);
  const trusted = useStore((s) => s.workspaceTrusted);
  const saving = useStore((s) => s.llmConfigSaving);
  const resetting = useStore((s) => s.conversationResetting || s.taskSwitching);
  const resetAttempt = useStore((s) => s.conversationResetAttempt);

  const llm = settings?.llm;
  const destination = providerOrigin(llm?.baseURL ?? "");
  const modelNotice = modelsLoading ? "Checking model list…"
    : discoveryFailed ? "Could not load models. Check provider settings."
    : modelsLoaded && llm?.model && !models.includes(llm.model) ? "Selected model was not listed by this provider."
    : "";
  const settingsBlocked = Boolean(settingsError) || saving || resetting;
  const needsTrust = agentMode && !trusted;
  const sendBlocked = settingsBlocked || !destination || !llm?.model || needsTrust || workspaceTransitioning;

  useEffect(() => {
    setAttachment(undefined);
  }, [active, agentMode, llm?.baseURL, llm?.provider, llm?.model, resetAttempt]);
  useEffect(() => {
    if (!chatStreaming && !input) setAttachment(undefined);
  }, [chatStreaming, input]);
  const settingsDiagnosticId = settingsError ? "assistant-settings-error" : undefined;

  const submit = () => {
    const t = input;
    if (!t.trim() || chatStreaming || sendBlocked || (attachment && attachment !== active)) return;
    onSend();
    if (agentMode) void sendAgent(t);
    else void sendChat(t, attachment);
  };

  return (
    <div className="assistant__composer">
      <div className="assistant__context">
        <button className="assistant__destination" onClick={openSettings} title={destination || "Provider settings"}>
          {destination || "Choose a provider"}{destination && !llm?.model && " · Choose a model"}
        </button>
        {modelNotice && <span className="assistant__notice" role="status">{modelNotice}</span>}
      </div>
      {agentMode && (
        <p className="assistant__disclosure">
          Agent can read workspace files and send their contents to this provider. Exclude secrets before starting.
        </p>
      )}
      <div className="assistant__input">
        <textarea
          aria-label="Message"
          value={chatStreaming ? "" : input}
          disabled={chatStreaming || workspaceTransitioning || resetting}
          placeholder={
            workspaceTransitioning ? "Switching workspaces…" :
            pending ? "Waiting for your approval…" :
            chatStreaming ? "Working…" :
            agentMode ? "Describe the task…" : "Ask a question…"
          }
          onChange={(event) => setInput(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === "Enter" && !event.shiftKey && !event.nativeEvent.isComposing) {
              event.preventDefault();
              submit();
            }
          }}
        />
        <div className="assistant__actions">
          <select
            className="assistant__model"
            value={llm?.model ?? ""}
            disabled={settingsBlocked || chatStreaming}
            aria-describedby={settingsDiagnosticId}
            onChange={(e) => void saveLLMConfig({ model: e.target.value })}
            aria-label="Model"
            title={llm?.model || "Choose a model"}
          >
            {!llm?.model && <option value="" disabled>{models.length ? "Choose model" : "No model"}</option>}
            {llm?.model && !models.includes(llm.model) && <option value={llm.model}>{llm.model}</option>}
            {models.map((m) => (
              <option key={m} value={m}>
                {m}
              </option>
            ))}
          </select>
          {!agentMode && canAttach(active) && (
            <button
              className="assistant__attachment"
              title={active.path}
              aria-pressed={attachment === active}
              disabled={chatStreaming || settingsBlocked}
              onClick={() => setAttachment(attachment === active ? undefined : active)}
            >
              {attachment === active ? <X size={14} aria-hidden="true" /> : <Paperclip size={14} aria-hidden="true" />}
              <span>{attachment === active ? "Remove" : "Attach"} <bdi>{active.name}</bdi></span>
              {active.content.length > ASK_CONTEXT_LIMIT && <small>First 24k only</small>}
            </button>
          )}
          {chatStreaming ? (
            <button className="btn btn--primary assistant__send" onClick={cancelChat} title={stopping ? "Stopping…" : "Stop"} aria-label={stopping ? "Stopping…" : "Stop"} disabled={stopping}>
              <Square size={14} /> {stopping && <span>Stopping…</span>}
            </button>
          ) : (
            <button
              className="btn btn--primary assistant__send"
              onClick={submit}
              disabled={sendBlocked || !input.trim()}
              aria-label="Send"
              title="Send (Enter)"
            >
              <ArrowUp size={17} />
            </button>
          )}
        </div>
      </div>
    </div>
  );
}
