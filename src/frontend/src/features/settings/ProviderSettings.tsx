import CredentialRecovery from "./CredentialRecovery";
import { useId, useLayoutEffect, useRef, useState, type FormEvent } from "react";
import ConfirmModal from "../../components/ConfirmModal";
import {
  DEFAULT_LLM_TIMEOUT_SECONDS,
  isLLMProvider,
  LLM_PROVIDER_DEFAULTS,
  llmConfigError,
  MAX_LLM_TIMEOUT_SECONDS,
  mergeLLMConfig,
  MIN_LLM_TIMEOUT_SECONDS,
  normalizedLLMBaseURL,
  REMOVE_KEY_BEFORE_SWITCH,
  sameLLMCredentialScope,
  sameLLMEndpoint,
  validLLMBaseURL,
} from "../../state/llmProviderSettings";
import { useStore, type LLMConfig } from "../../state/store";

function draftFrom(config: LLMConfig) {
  return {
    provider: config.provider,
    baseURL: normalizedLLMBaseURL(config.baseURL),
    model: config.model,
    timeout: String(config.requestTimeoutSec || DEFAULT_LLM_TIMEOUT_SECONDS),
  };
}

export default function ProviderSettings({ llm, onDraftChange }: {
  llm: LLMConfig;
  onDraftChange?: (dirty: boolean) => void;
}) {
  const [draft, setDraft] = useState(() => draftFrom(llm));
  const [saveError, setSaveError] = useState("");
  const [keyError, setKeyError] = useState("");
  const [hasTypedKey, setHasTypedKey] = useState(false);
  const [confirmRemoveKey, setConfirmRemoveKey] = useState(false);
  const keyInput = useRef<HTMLInputElement>(null);
  const modelListId = useId();
  const llmConfigSaving = useStore((state) => state.llmConfigSaving);
  const assistantBusy = useStore((state) => state.chatStreaming || state.workspaceTransitioning || state.conversationResetting);
  const hasConversation = useStore((state) => state.chat.length > 0 || state.pausedTasks.some((task) => task.chat.length > 0));
  const keyStatus = useStore((state) => state.llmAPIKeyStatus);
  const keyStatusMessage = useStore((state) => state.llmAPIKeyStatusMessage);
  const saveLLMConfig = useStore((state) => state.saveLLMConfig);
  const setApiKey = useStore((state) => state.setApiKey);
  const loadModels = useStore((state) => state.loadModels);
  const models = useStore((state) => state.models);
  const modelsLoaded = useStore((state) => state.modelsLoaded);
  const modelsLoading = useStore((state) => state.modelsLoading);
  const modelsError = useStore((state) => state.modelsError);

  const patch = { provider: draft.provider, baseURL: draft.baseURL, model: draft.model, requestTimeoutSec: Number(draft.timeout) };
  const candidate = mergeLLMConfig(llm, patch);
  const endpointChanged = !sameLLMEndpoint(llm, candidate);
  const dirty = draft.provider !== llm.provider || draft.baseURL !== normalizedLLMBaseURL(llm.baseURL) ||
    draft.model !== llm.model || draft.timeout !== draftFrom(llm).timeout;
  useLayoutEffect(() => {
    onDraftChange?.(dirty || hasTypedKey);
    return () => onDraftChange?.(false);
  }, [dirty, hasTypedKey, onDraftChange]);
  const ownsKey = Boolean(llm.apiKeyRef) || keyStatus === "verified" || keyStatus === "quarantined";
  const protectedKey = ownsKey && !sameLLMCredentialScope(llm, candidate);
  const unavailableKey = keyStatus === "unavailable";
  const unavailableKeySwitchMessage = "Credential storage is unavailable. Restore access and retry loading settings before changing the provider or base URL. The saved key remains attached to its original destination.";
  const busy = llmConfigSaving || assistantBusy;
  const savedBaseURL = normalizedLLMBaseURL(llm.baseURL);
  const savedEndpointValid = validLLMBaseURL(savedBaseURL);
  const unsupportedURLFields = /[?#]/.test(draft.baseURL) || normalizedLLMBaseURL(draft.baseURL) !== draft.baseURL.trim();
  const saveBlock = dirty
    ? (hasTypedKey ? "Save or clear the API key entry before saving AI settings." : null) ??
      (unsupportedURLFields ? "Remove credentials, query strings and fragments from the base URL." : null) ??
      llmConfigError(candidate) ?? (protectedKey ? unavailableKey ? unavailableKeySwitchMessage : REMOVE_KEY_BEFORE_SWITCH : null) ??
      (endpointChanged && hasConversation ? "Clear conversations in all tasks before changing the provider or base URL." : null)
    : null;
  const canUseModels = savedEndpointValid && !endpointChanged;
  const canWriteKey = savedEndpointValid && !endpointChanged && !busy && !unavailableKey;

  const clearKeyInput = () => {
    if (keyInput.current) keyInput.current.value = "";
    setHasTypedKey(false);
    setKeyError("");
  };

  const chooseProvider = (provider: string) => {
    if (!isLLMProvider(provider)) return;
    clearKeyInput();
    setSaveError("");
    setDraft({ ...draft, provider, ...LLM_PROVIDER_DEFAULTS[provider] });
  };

  const changeBaseURL = (baseURL: string) => {
    const changed = !sameLLMEndpoint(draft, { ...draft, baseURL });
    if (changed) clearKeyInput();
    setSaveError("");
    setDraft({ ...draft, baseURL, model: changed ? "" : draft.model });
  };

  const submitConfig = async (event: FormEvent) => {
    event.preventDefault();
    if (!dirty || busy || saveBlock) return;
    setSaveError("");
    const result = await saveLLMConfig(patch);
    if (!result.ok) {
      setSaveError(result.message);
    } else {
      const saved = useStore.getState().settings?.llm;
      if (saved) setDraft(draftFrom(saved));
    }
  };

  const submitKey = async (event: FormEvent) => {
    event.preventDefault();
    const value = keyInput.current?.value;
    if (!canWriteKey || !value?.trim()) return;
    setKeyError("");
    if (await setApiKey(value.trim())) clearKeyInput();
    else setKeyError(useStore.getState().status?.message || "Could not save the API key.");
  };

  const removeKey = async () => {
    setKeyError("");
    if (await setApiKey("")) {
      clearKeyInput();
      setConfirmRemoveKey(false);
    } else {
      setKeyError(useStore.getState().status?.message || "Could not remove the API key.");
    }
  };

  return (
    <section className="settingsv__group">
      <h3>AI provider</h3>
      <p className="settingsv__note">
        Saved destination <code><bdi>{savedBaseURL || "No base URL"}</bdi></code>
      </p>
      <form onSubmit={(event) => void submitConfig(event)}>
        <div className="settingsv__provider">
          <label className="settingsv__row settingsv__col">
            <span>Provider</span>
            <select value={draft.provider} disabled={busy} onChange={(event) => chooseProvider(event.target.value)}>
              {!isLLMProvider(draft.provider) && <option value={draft.provider}>Choose a provider</option>}
              <option value="ollama">Ollama</option>
              <option value="openai">OpenAI</option>
              <option value="custom">Custom (OpenAI-compatible)</option>
            </select>
          </label>
          <label className="settingsv__row settingsv__col">
            <span>Model</span>
            <input
              value={draft.model}
              disabled={busy}
              list={canUseModels && models.length ? modelListId : undefined}
              placeholder="Enter a model ID"
              spellCheck={false}
              onChange={(event) => {
                setSaveError("");
                setDraft({ ...draft, model: event.target.value });
              }}
            />
          </label>
        </div>
        <label className="settingsv__row settingsv__col">
          <span>Base URL</span>
          <input
            type="text"
            inputMode="url"
            value={draft.baseURL}
            disabled={busy}
            spellCheck={false}
            onChange={(event) => changeBaseURL(event.target.value)}
          />
        </label>
        <p className="settingsv__note">
          Use a public endpoint or a service on this computer at <code>localhost</code>, <code>127.0.0.1</code> or <code>[::1]</code>.
          Private LAN endpoints are blocked. Enter the base URL without credentials, a query string, or a fragment.
        </p>
        {canUseModels && models.length > 0 && (
          <datalist id={modelListId}>{models.map((model) => <option key={model} value={model} />)}</datalist>
        )}
        {draft.provider === "ollama" && !draft.model.trim() && (
          <p className="settingsv__note">An empty model uses <code>{LLM_PROVIDER_DEFAULTS.ollama.model}</code>.</p>
        )}
        {canUseModels && modelsLoaded && draft.model.trim() && !models.includes(draft.model.trim()) && (
          <p className="settingsv__note">The saved endpoint did not list this model. Check the model ID before sending.</p>
        )}
        {canUseModels && modelsLoaded && models.length === 0 && (
          <p className="settingsv__note">The saved endpoint returned an empty model list. Enter a model ID to continue.</p>
        )}
        {canUseModels && modelsError && <p className="settingsv__note" role="alert">Model discovery failed. {modelsError}</p>}
        <label className="settingsv__row">
          <span>Request timeout (seconds)</span>
          <input
            type="number"
            min={MIN_LLM_TIMEOUT_SECONDS}
            max={MAX_LLM_TIMEOUT_SECONDS}
            value={draft.timeout}
            disabled={busy}
            onChange={(event) => {
              setSaveError("");
              setDraft({ ...draft, timeout: event.target.value });
            }}
          />
        </label>
        {saveBlock && <p className="settingsv__note" role="status">{saveBlock}</p>}
        {dirty && assistantBusy && <p className="settingsv__note" role="status">Wait for the current assistant request or workspace change to finish.</p>}
        {saveError && <p className="settingsv__error" role="alert">{saveError}</p>}
        <div className="settingsv__actions">
          <button type="submit" className="btn btn--primary" disabled={!dirty || busy || Boolean(saveBlock)}>
            {llmConfigSaving ? "Saving…" : "Save AI settings"}
          </button>
          <button type="button" className="btn" disabled={busy || !canUseModels || modelsLoading} onClick={() => void loadModels()}>
            {modelsLoading ? "Loading models…" : "Load models"}
          </button>
          {dirty && (
            <button type="button" className="btn" disabled={busy} onClick={() => {
              setDraft(draftFrom(llm));
              setSaveError("");
              clearKeyInput();
            }}>
              Reset draft
            </button>
          )}
        </div>
      </form>
      <form onSubmit={(event) => void submitKey(event)}>
        <label className="settingsv__row settingsv__col">
          <span>
            API key for saved destination
            {keyStatus === "verified" && <em className="settingsv__set">stored</em>}
            {keyStatus === "quarantined" && <em className="settingsv__pending">re-entry required</em>}
            {unavailableKey && <em className="settingsv__pending">unavailable</em>}
          </span>
          <input
            ref={keyInput}
            type="password"
            placeholder="Enter a key if this provider requires one"
            autoComplete="off"
            spellCheck={false}
            disabled={!canWriteKey}
            onChange={(event) => setHasTypedKey(Boolean(event.target.value.trim()))}
          />
        </label>
        {endpointChanged && <p className="settingsv__note">Save the new destination before loading models or adding its API key.</p>}
        {keyStatusMessage && <p className="settingsv__note" role="status">{keyStatusMessage}</p>}
        {unavailableKey && ownsKey && <p className="settingsv__note" role="note">{unavailableKeySwitchMessage} No key was deleted or detached.</p>}
        {keyError && !confirmRemoveKey && <p className="settingsv__error" role="alert">{keyError}</p>}
        <div className="settingsv__actions">
          <button type="submit" className="btn" disabled={!canWriteKey || !hasTypedKey}>Save API key</button>
          {hasTypedKey && <button type="button" className="btn" disabled={busy} onClick={clearKeyInput}>Clear API key entry</button>}
          {ownsKey && !unavailableKey && (
            <button type="button" className="btn btn--danger" disabled={busy} onClick={() => setConfirmRemoveKey(true)}>
              Remove stored key
            </button>
          )}
        </div>
      </form>
      <CredentialRecovery disabled={busy} />
      {confirmRemoveKey && (
        <ConfirmModal
          title="Remove stored API key?"
          body={
            <>
              Delete the API key for <code><bdi>{savedBaseURL}</bdi></code> from credential storage.
              {keyError && <p role="alert">{keyError}</p>}
            </>
          }
          confirmLabel="Remove key"
          danger
          onCancel={() => {
            setKeyError("");
            setConfirmRemoveKey(false);
          }}
          onConfirm={() => void removeKey()}
        />
      )}
    </section>
  );
}
