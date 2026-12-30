import { hasConversation } from "./taskSlice";
import type { StateCreator } from "zustand";
import { Settings, SecretService, errMessage, type SettingsModel, type EditorSettings } from "../../api/services";
import type { ThemePreference } from "../../lib/theme";
import type { AgentConfig, LLMCredentialState, LLMConfig, State } from "../storeTypes";
import { latestSettingsMutation, claimSettingsMutation, enqueueSettingsMutation } from "../operations";
import {
  llmConfigError,
  mergeLLMConfig,
  REMOVE_KEY_BEFORE_SWITCH,
  sameLLMCredentialScope,
  sameLLMEndpoint,
  type LLMConfigPatch,
} from "../llmProviderSettings";
import {
  loadAuthoritativeSettingsState,
  API_KEY_REF,
  applyUIFont,
  agentConfigFromSettings,
  clampAgentConfig,
} from "../settingsState";

export interface SettingsSlice {
  settings: SettingsModel | null;
  settingsError: string | null;
  llmAPIKeyStatus: LLMCredentialState;
  llmAPIKeyStatusMessage: string;
  llmAPIKeyAvailable: boolean;
  credentialResetAvailable: boolean;
  resetUnreadableCredentials: () => Promise<string>;
  llmConfigSaving: boolean;
  saveLLMConfig: (patch: LLMConfigPatch) => Promise<LLMConfigSaveResult>;
  saveAgentConfig: (patch: Partial<AgentConfig>) => Promise<void>;
  clearRecentFolders: () => Promise<void>;
  saveEditorConfig: (patch: Partial<EditorSettings>) => Promise<void>;
  setUIFontSize: (n: number) => Promise<void>;
  savePreference: (patch: { theme: ThemePreference } | { uiFontSize: number } | { disableIndexCache: boolean }) => Promise<void>;
  retrySettings: () => Promise<void>;
  checkSettingsError: () => Promise<void>;
  setApiKey: (value: string) => Promise<boolean>;
}

type LLMConfigSaveResult = { ok: true } | { ok: false; message: string };

const LLM_CONFIG_BUSY = "Wait for the current assistant request or workspace change to finish before saving AI settings.";
const CLEAR_CHAT_BEFORE_SWITCH = "Clear the assistant conversation before changing the provider or base URL.";

function llmConfigBusy(state: State): boolean {
  return state.taskSwitching || state.workspaceTransitioning || state.chatStreaming || state.conversationResetting;
}

function llmSettingsPatch(state: State, loaded: Awaited<ReturnType<typeof loadAuthoritativeSettingsState>>, mutation: number) {
  // Other settings controls may have a newer optimistic value. Their writes
  // were queued behind ours, so publish the committed LLM domain separately.
  const isLatest = mutation === latestSettingsMutation;
  return {
    ...loaded,
    settings: isLatest || !state.settings ? loaded.settings : { ...state.settings, llm: loaded.settings.llm },
    ...(isLatest ? { recents: loaded.settings.recentWorkspaces ?? [] } : {}),
  };
}

function credentialWouldChange(current: LLMConfig, candidate: LLMConfig, storedKey: boolean): boolean {
  return storedKey && !sameLLMCredentialScope(current, candidate);
}

export const createSettingsSlice: StateCreator<State, [], [], SettingsSlice> = (set, get) => ({
  settings: null,
  settingsError: null,
  llmAPIKeyStatus: "missing",
  llmAPIKeyStatusMessage: "",
  llmAPIKeyAvailable: false,
  credentialResetAvailable: false,
  llmConfigSaving: false,

  checkSettingsError: async () => {
    const mutation = latestSettingsMutation;
    try {
      const diagnostic = (await Settings.LoadError()).trim();
      if (diagnostic && mutation === latestSettingsMutation) set({ settingsError: diagnostic });
    } catch {
      // The original request error remains visible if diagnostics fail.
    }
  },

  retrySettings: async () => {
    const state = get();
    if (!state.settingsError || state.llmConfigSaving || llmConfigBusy(state)) return;
    const mutation = claimSettingsMutation();
    set({ llmConfigSaving: true });
    try {
      const loaded = await enqueueSettingsMutation(async () => {
        await Settings.RetryLoad();
        return loadAuthoritativeSettingsState();
      });
      if (mutation !== latestSettingsMutation) return;
      if (hasConversation(get()) && (!state.settings || !sameLLMEndpoint(state.settings.llm, loaded.settings.llm))) {
        set({ settingsError: CLEAR_CHAT_BEFORE_SWITCH });
        get().setStatus(CLEAR_CHAT_BEFORE_SWITCH, "error");
        return;
      }
      get().invalidateModels();
      set({ ...loaded, recents: loaded.settings.recentWorkspaces ?? [] });
      applyUIFont(loaded.settings.uiFontSize);
      if (!loaded.settingsError) get().setStatus("Settings reloaded.", "success");
    } catch (error) {
      if (mutation === latestSettingsMutation) set({ settingsError: errMessage(error) });
    } finally {
      set({ llmConfigSaving: false });
    }
  },

  saveLLMConfig: async (patch) => {
    const requested = get();
    const current = requested.settings?.llm;
    const reportError = (message: string) => {
      get().setStatus(message, "error");
      return { ok: false as const, message };
    };
    if (requested.settingsError) return reportError(requested.settingsError);
    if (!current) return reportError("Wait for settings to load before saving AI settings.");
    if (requested.llmConfigSaving) return reportError("AI settings are being saved.");
    if (llmConfigBusy(requested)) return reportError(LLM_CONFIG_BUSY);

    const candidate = mergeLLMConfig(current, patch);
    const validation = llmConfigError(candidate);
    if (validation) return reportError(validation);
    const changedEndpoint = !sameLLMEndpoint(current, candidate);
    if (changedEndpoint && hasConversation(requested)) return reportError(CLEAR_CHAT_BEFORE_SWITCH);
    if (credentialWouldChange(current, candidate, Boolean(current.apiKeyRef) || requested.llmAPIKeyAvailable)) {
      return reportError(REMOVE_KEY_BEFORE_SWITCH);
    }

    const mutation = claimSettingsMutation();
    set({ llmConfigSaving: true });
    if (changedEndpoint) get().invalidateModels();
    try {
      return await enqueueSettingsMutation(async () => {
        try {
          const base = await Settings.Load();
          if (!sameLLMEndpoint(base.llm, current)) {
            throw new Error("The saved endpoint changed. Review it before saving AI settings.");
          }
          const next = mergeLLMConfig(base.llm, patch);
          const latest = get();
          if (llmConfigBusy(latest)) return reportError(LLM_CONFIG_BUSY);
          if (changedEndpoint && hasConversation(latest)) return reportError(CLEAR_CHAT_BEFORE_SWITCH);
          if (credentialWouldChange(base.llm, next, Boolean(base.llm.apiKeyRef))) {
            throw new Error(REMOVE_KEY_BEFORE_SWITCH);
          }
          await Settings.Save({ ...base, llm: next });
          const loaded = await loadAuthoritativeSettingsState();
          set((state) => llmSettingsPatch(state, loaded, mutation));
          if (loaded.settingsError) return reportError(loaded.settingsError);
          get().setStatus("AI settings saved", "success");
          return { ok: true as const };
        } catch (e) {
          try {
            const loaded = await loadAuthoritativeSettingsState();
            if (!sameLLMEndpoint(current, loaded.settings.llm) || current.apiKeyRef !== loaded.settings.llm.apiKeyRef) {
              get().invalidateModels();
            }
            set((state) => llmSettingsPatch(state, loaded, mutation));
          } catch {
            // A failed readback can leave the renderer and backend pointing at
            // different endpoints. Keep sends blocked until settings reload.
            set({ settingsError: "The saved AI endpoint could not be verified. Restart Novera to reload settings." });
          }
          return reportError(errMessage(e));
        }
      });
    } finally {
      set({ llmConfigSaving: false });
    }
  },

  saveAgentConfig: async (patch: Partial<AgentConfig>) => {
    const cur = get().settings;
    if (!cur) return;
    if (get().settingsError) {
      get().setStatus(get().settingsError!, "error");
      return;
    }
    const current = agentConfigFromSettings(cur);
    const agent = clampAgentConfig(patch, current);
    const next = { ...cur, agent } as SettingsModel & { agent: AgentConfig };
    const mutation = claimSettingsMutation();
    set({ settings: next });
    try {
      const loaded = await enqueueSettingsMutation(async () => {
        const base = await Settings.Load();
        const candidate = {
          ...base,
          agent: clampAgentConfig(patch, agentConfigFromSettings(base)),
        } as SettingsModel & { agent: AgentConfig };
        await Settings.Save(candidate as SettingsModel);
        return loadAuthoritativeSettingsState();
      });
      if (mutation === latestSettingsMutation) {
        set({
          ...loaded,
          recents: loaded.settings.recentWorkspaces ?? [],
        });
      }
    } catch (e) {
      if (mutation === latestSettingsMutation) {
        try {
          const loaded = await enqueueSettingsMutation(loadAuthoritativeSettingsState);
          if (mutation === latestSettingsMutation) {
            set({
              ...loaded,
              recents: loaded.settings.recentWorkspaces ?? [],
            });
          }
        } catch {
          if (get().settings === next) set({ settings: cur });
        }
        get().setStatus(errMessage(e), "error");
      }
    }
  },

  clearRecentFolders: async () => {
    const state = get();
    if (state.isOpen || state.workspaceTransitioning || !state.settings || state.settingsError) return;
    const mutation = claimSettingsMutation();
    try {
      await enqueueSettingsMutation(async () => {
        const current = await Settings.Load();
        if (get().isOpen || get().workspaceTransitioning || mutation !== latestSettingsMutation) return;
        const saved = { ...current, lastWorkspace: "", recentWorkspaces: [] };
        await Settings.Save(saved);
        if (mutation === latestSettingsMutation) set({ settings: saved, recents: [] });
      });
    } catch (error) {
      get().setStatus(errMessage(error), "error");
    }
  },

  saveEditorConfig: async (patch: Partial<EditorSettings>) => {
    const cur = get().settings;
    if (!cur) return;
    if (get().settingsError) {
      get().setStatus(get().settingsError!, "error");
      return;
    }
    // Clamp numeric prefs so an out-of-range value can't be persisted regardless
    // of how it was entered (the inputs' min/max attributes are only advisory).
    const clamped: Partial<EditorSettings> = { ...patch };
    if (clamped.fontSize !== undefined) clamped.fontSize = Math.max(9, Math.min(28, Math.round(clamped.fontSize)));
    if (clamped.tabSize !== undefined) clamped.tabSize = Math.max(1, Math.min(8, Math.round(clamped.tabSize)));
    const next = { ...cur, editor: { ...cur.editor, ...clamped } };
    const mutation = claimSettingsMutation();
    set({ settings: next });
    try {
      const loaded = await enqueueSettingsMutation(async () => {
        const base = await Settings.Load();
        const candidate = { ...base, editor: { ...base.editor, ...clamped } };
        await Settings.Save(candidate);
        return loadAuthoritativeSettingsState();
      });
      if (mutation === latestSettingsMutation) {
        set({
          ...loaded,
          recents: loaded.settings.recentWorkspaces ?? [],
        });
      }
    } catch (e) {
      if (mutation === latestSettingsMutation) {
        try {
          const loaded = await enqueueSettingsMutation(loadAuthoritativeSettingsState);
          if (mutation === latestSettingsMutation) {
            set({
              ...loaded,
              recents: loaded.settings.recentWorkspaces ?? [],
            });
          }
        } catch {
          if (get().settings === next) set({ settings: cur });
        }
        get().setStatus(errMessage(e), "error");
      }
    }
  },

  setUIFontSize: (n) => get().savePreference({ uiFontSize: Math.max(10, Math.min(20, Math.round(n))) }),

  savePreference: async (patch) => {
    const cur = get().settings;
    if (!cur) return;
    if (get().settingsError) {
      get().setStatus(get().settingsError!, "error");
      return;
    }
    const next = { ...cur, ...patch };
    const mutation = claimSettingsMutation();
    set({ settings: next });
    if ("uiFontSize" in patch) applyUIFont(patch.uiFontSize);
    try {
      const loaded = await enqueueSettingsMutation(async () => {
        const base = await Settings.Load();
        await Settings.Save({ ...base, ...patch });
        return loadAuthoritativeSettingsState();
      });
      if (mutation === latestSettingsMutation) {
        set({
          ...loaded,
          recents: loaded.settings.recentWorkspaces ?? [],
        });
        applyUIFont(loaded.settings.uiFontSize);
      }
    } catch (e) {
      if (mutation === latestSettingsMutation) {
        try {
          const loaded = await enqueueSettingsMutation(loadAuthoritativeSettingsState);
          if (mutation === latestSettingsMutation) {
            set({
              ...loaded,
              recents: loaded.settings.recentWorkspaces ?? [],
            });
            applyUIFont(loaded.settings.uiFontSize);
          }
        } catch {
          if (get().settings === next) {
            set({ settings: cur });
            applyUIFont(cur.uiFontSize);
          }
        }
        get().setStatus(errMessage(e), "error");
      }
    }
  },

  resetUnreadableCredentials: async () => {
    const ready = () => {
      const state = get();
      return state.credentialResetAvailable && !state.settingsError && !llmConfigBusy(state);
    };
    if (get().llmConfigSaving || !ready()) throw new Error("Credential recovery is currently unavailable.");
    const mutation = claimSettingsMutation();
    set({ llmConfigSaving: true });
    get().invalidateModels();
    try {
      return await enqueueSettingsMutation(async () => {
        if (!ready()) throw new Error("Credential recovery is currently unavailable.");
        const backup = await Settings.ResetUnreadableCredentials();
        try {
          const loaded = await loadAuthoritativeSettingsState();
          set((state) => llmSettingsPatch(state, loaded, mutation));
          await get().loadDbProfiles();
        } catch {
          set({ settingsError: "Credentials were backed up. Restart Novera to reload settings." });
        }
        return backup;
      });
    } finally {
      set({ llmConfigSaving: false });
    }
  },

  setApiKey: async (value: string) => {
    const requested = get();
    const current = requested.settings?.llm;
    if (requested.settingsError) {
      get().setStatus(requested.settingsError, "error");
      return false;
    }
    if (!current || requested.llmConfigSaving) return false;
    if (llmConfigBusy(requested)) {
      get().setStatus(LLM_CONFIG_BUSY, "error");
      return false;
    }
    const mutation = claimSettingsMutation();
    set({ llmConfigSaving: true });
    get().invalidateModels();
    try {
      return await enqueueSettingsMutation(async () => {
        try {
          const base = await Settings.Load();
          if (!sameLLMEndpoint(current, base.llm)) {
            throw new Error("The saved endpoint changed. Review it before changing its API key.");
          }
          if (llmConfigBusy(get())) throw new Error(LLM_CONFIG_BUSY);
          if (value.trim()) await SecretService.SetKey(API_KEY_REF, value);
          else await SecretService.DeleteKey(API_KEY_REF);
          const loaded = await loadAuthoritativeSettingsState();
          set((state) => llmSettingsPatch(state, loaded, mutation));
          if (loaded.settingsError) {
            get().setStatus(loaded.settingsError, "error");
            return false;
          }
          get().setStatus(value.trim() ? "API key saved" : "Stored API key removed", "success");
          return true;
        } catch (e) {
          try {
            const loaded = await loadAuthoritativeSettingsState();
            set((state) => llmSettingsPatch(state, loaded, mutation));
          } catch {
            set({ settingsError: "The saved AI endpoint and API key could not be verified. Restart Novera to reload settings." });
          }
          get().setStatus(errMessage(e), "error");
          return false;
        }
      });
    } finally {
      set({ llmConfigSaving: false });
    }
  },
});
