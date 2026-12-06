import type { StateCreator } from "zustand";
import { Settings, SecretService, errMessage, type SettingsModel, type EditorSettings } from "../../api/services";
import { stripUrlCredentials } from "../../lib/security/urlCredentials";
import type { LLMConfig, AgentConfig, LLMCredentialState, State } from "../storeTypes";
import { latestSettingsMutation, claimSettingsMutation, enqueueSettingsMutation } from "../operations";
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
  saveLLMConfig: (patch: Partial<LLMConfig>) => Promise<void>;
  saveAgentConfig: (patch: Partial<AgentConfig>) => Promise<void>;
  saveEditorConfig: (patch: Partial<EditorSettings>) => Promise<void>;
  setUIFontSize: (n: number) => Promise<void>;
  setApiKey: (value: string) => Promise<boolean>;
}

export const createSettingsSlice: StateCreator<State, [], [], SettingsSlice> = (set, get) => ({
  settings: null,
  settingsError: null,
  llmAPIKeyStatus: "missing",
  llmAPIKeyStatusMessage: "",
  llmAPIKeyAvailable: false,

  saveLLMConfig: async (patch: Partial<LLMConfig>) => {
    const cur = get().settings;
    if (!cur) return;
    if (get().settingsError) {
      get().setStatus(get().settingsError!, "error");
      return;
    }
    const normalizedPatch = { ...patch };
    if (normalizedPatch.baseURL !== undefined) normalizedPatch.baseURL = stripUrlCredentials(normalizedPatch.baseURL);
    const next = { ...cur, llm: { ...cur.llm, ...normalizedPatch } };
    const mutation = claimSettingsMutation();
    set({ settings: next });
    try {
      const loaded = await enqueueSettingsMutation(async () => {
        // Merge this domain patch into the state that actually precedes it in
        // the backend queue. This preserves recents and other domains changed
        // while the optimistic renderer update was in flight.
        const base = await Settings.Load();
        const candidate = { ...base, llm: { ...base.llm, ...normalizedPatch } };
        await Settings.Save(candidate);
        return loadAuthoritativeSettingsState();
      });
      if (mutation === latestSettingsMutation) {
        set({
          settings: loaded.settings,
          settingsError: loaded.settingsError,
          llmAPIKeyStatus: loaded.llmAPIKeyStatus,
          llmAPIKeyStatusMessage: loaded.llmAPIKeyStatusMessage,
          llmAPIKeyAvailable: loaded.llmAPIKeyAvailable,
          recents: loaded.settings.recentWorkspaces ?? [],
        });
        if (loaded.settingsError) get().setStatus(loaded.settingsError, "error");
      }
    } catch (e) {
      if (mutation === latestSettingsMutation) {
        // Restore the backend-authoritative snapshot on rejection so controls
        // never keep displaying a value that was not persisted.
        try {
          const loaded = await enqueueSettingsMutation(loadAuthoritativeSettingsState);
          if (mutation === latestSettingsMutation) {
            set({
              settings: loaded.settings,
              settingsError: loaded.settingsError,
              llmAPIKeyStatus: loaded.llmAPIKeyStatus,
              llmAPIKeyStatusMessage: loaded.llmAPIKeyStatusMessage,
              llmAPIKeyAvailable: loaded.llmAPIKeyAvailable,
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
          settings: loaded.settings,
          settingsError: loaded.settingsError,
          llmAPIKeyStatus: loaded.llmAPIKeyStatus,
          llmAPIKeyStatusMessage: loaded.llmAPIKeyStatusMessage,
          llmAPIKeyAvailable: loaded.llmAPIKeyAvailable,
          recents: loaded.settings.recentWorkspaces ?? [],
        });
      }
    } catch (e) {
      if (mutation === latestSettingsMutation) {
        try {
          const loaded = await enqueueSettingsMutation(loadAuthoritativeSettingsState);
          if (mutation === latestSettingsMutation) {
            set({
              settings: loaded.settings,
              settingsError: loaded.settingsError,
              llmAPIKeyStatus: loaded.llmAPIKeyStatus,
              llmAPIKeyStatusMessage: loaded.llmAPIKeyStatusMessage,
              llmAPIKeyAvailable: loaded.llmAPIKeyAvailable,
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
          settings: loaded.settings,
          settingsError: loaded.settingsError,
          llmAPIKeyStatus: loaded.llmAPIKeyStatus,
          llmAPIKeyStatusMessage: loaded.llmAPIKeyStatusMessage,
          llmAPIKeyAvailable: loaded.llmAPIKeyAvailable,
          recents: loaded.settings.recentWorkspaces ?? [],
        });
      }
    } catch (e) {
      if (mutation === latestSettingsMutation) {
        try {
          const loaded = await enqueueSettingsMutation(loadAuthoritativeSettingsState);
          if (mutation === latestSettingsMutation) {
            set({
              settings: loaded.settings,
              settingsError: loaded.settingsError,
              llmAPIKeyStatus: loaded.llmAPIKeyStatus,
              llmAPIKeyStatusMessage: loaded.llmAPIKeyStatusMessage,
              llmAPIKeyAvailable: loaded.llmAPIKeyAvailable,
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

  setUIFontSize: async (n: number) => {
    const size = Math.max(10, Math.min(20, Math.round(n)));
    const cur = get().settings;
    if (!cur) return;
    if (get().settingsError) {
      get().setStatus(get().settingsError!, "error");
      return;
    }
    const next = { ...cur, uiFontSize: size };
    const mutation = claimSettingsMutation();
    set({ settings: next });
    applyUIFont(size);
    try {
      const loaded = await enqueueSettingsMutation(async () => {
        const base = await Settings.Load();
        await Settings.Save({ ...base, uiFontSize: size });
        return loadAuthoritativeSettingsState();
      });
      if (mutation === latestSettingsMutation) {
        set({
          settings: loaded.settings,
          settingsError: loaded.settingsError,
          llmAPIKeyStatus: loaded.llmAPIKeyStatus,
          llmAPIKeyStatusMessage: loaded.llmAPIKeyStatusMessage,
          llmAPIKeyAvailable: loaded.llmAPIKeyAvailable,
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
              settings: loaded.settings,
              settingsError: loaded.settingsError,
              llmAPIKeyStatus: loaded.llmAPIKeyStatus,
              llmAPIKeyStatusMessage: loaded.llmAPIKeyStatusMessage,
              llmAPIKeyAvailable: loaded.llmAPIKeyAvailable,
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

  setApiKey: async (value: string) => {
    if (get().settingsError) {
      get().setStatus(get().settingsError!, "error");
      return false;
    }
    const mutation = claimSettingsMutation();
    try {
      const loaded = await enqueueSettingsMutation(async () => {
        if (value.trim()) await SecretService.SetKey(API_KEY_REF, value);
        else await SecretService.DeleteKey(API_KEY_REF);
        return loadAuthoritativeSettingsState();
      });
      if (mutation === latestSettingsMutation) {
        set({
          settings: loaded.settings,
          settingsError: loaded.settingsError,
          llmAPIKeyStatus: loaded.llmAPIKeyStatus,
          llmAPIKeyStatusMessage: loaded.llmAPIKeyStatusMessage,
          llmAPIKeyAvailable: loaded.llmAPIKeyAvailable,
          recents: loaded.settings.recentWorkspaces ?? [],
        });
        get().setStatus(value.trim() ? "API key saved" : "Stored API key removed", "success");
      }
      return true;
    } catch (e) {
      if (mutation === latestSettingsMutation) {
        try {
          const loaded = await enqueueSettingsMutation(loadAuthoritativeSettingsState);
          if (mutation === latestSettingsMutation) {
            set({
              settings: loaded.settings,
              settingsError: loaded.settingsError,
              llmAPIKeyStatus: loaded.llmAPIKeyStatus,
              llmAPIKeyStatusMessage: loaded.llmAPIKeyStatusMessage,
              llmAPIKeyAvailable: loaded.llmAPIKeyAvailable,
              recents: loaded.settings.recentWorkspaces ?? [],
            });
          }
        } catch {
          // Keep the prior renderer state; the mutation error is still surfaced.
        }
        get().setStatus(errMessage(e), "error");
      }
      return false;
    }
  },
});
