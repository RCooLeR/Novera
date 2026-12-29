// Settings and assistant configuration defaults, clamps and the authoritative settings load.
import { Settings, type SettingsModel } from "../api/services";
import type { AgentConfig, LLMCredentialState } from "./storeTypes";

interface AuthoritativeSettingsState {
  settings: SettingsModel;
  settingsError: string | null;
  llmAPIKeyStatus: LLMCredentialState;
  llmAPIKeyStatusMessage: string;
  llmAPIKeyAvailable: boolean;
  credentialResetAvailable: boolean;
}

function isLLMCredentialState(value: unknown): value is LLMCredentialState {
  return value === "missing" || value === "verified" || value === "quarantined" || value === "unavailable";
}

export async function loadAuthoritativeSettingsState(): Promise<AuthoritativeSettingsState> {
  const settings = await Settings.Load();
  let settingsError: string | null = null;
  let credentialResetAvailable = false;
  let llmAPIKeyStatus: LLMCredentialState = "unavailable";
  let llmAPIKeyStatusMessage = "Credential storage status could not be verified.";
  try {
    settingsError = (await Settings.LoadError()).trim() || null;
  } catch {
    // Keep the successfully loaded settings usable if only the diagnostic call
    // is unavailable (for example, during a generated-binding version skew).
  }
  if (settingsError) {
    llmAPIKeyStatusMessage = settingsError;
  } else {
    try {
      const status = await Settings.GetLLMAPIKeyStatus();
      if (isLLMCredentialState(status.state)) {
        llmAPIKeyStatus = status.state;
        credentialResetAvailable = status.state === "unavailable" && status.resetAvailable === true;
        llmAPIKeyStatusMessage = typeof status.message === "string" ? status.message : "";
      }
    } catch {
      // Compatibility fallback for an older generated/backend binding. It
      // remains fail-closed and never upgrades opaque ref presence to verified.
      try {
        if (await Settings.HasLLMAPIKey()) {
          llmAPIKeyStatus = "verified";
          llmAPIKeyStatusMessage = "";
        } else if (settings.llm.apiKeyRef) {
          llmAPIKeyStatus = "quarantined";
          llmAPIKeyStatusMessage = "The stored credential is not usable for this provider origin; re-entry may be required.";
        } else {
          llmAPIKeyStatus = "missing";
          llmAPIKeyStatusMessage = "";
        }
      } catch {
        // Keep the unavailable state and diagnostic above.
      }
    }
  }
  return {
    settings,
    settingsError,
    llmAPIKeyStatus,
    llmAPIKeyStatusMessage,
    llmAPIKeyAvailable: llmAPIKeyStatus === "verified",
    credentialResetAvailable,
  };
}

export const API_KEY_REF = "llm.apikey";
// Ask-mode chat: cap how many recent user/assistant turns are re-sent each
// message so a long conversation can't blow past the model's context window.
export const MAX_CHAT_HISTORY = 20;
export const DEFAULT_OLLAMA_MODELS = ["gemma4:12b-it-q8_0", "gemma4:12b"];
export const DEFAULT_AGENT_CONFIG: AgentConfig = {
  maxToolOutputChars: 6000,
  stepBatch: 50,
  maxTotalSteps: 1000,
  historyWindowGroups: 8,
  commandTimeoutSec: 60,
};

export function applyUIFont(px: number) {
  document.documentElement.style.setProperty("--ui-base", `${px || 13}px`);
}

export function agentConfigFromSettings(settings: SettingsModel | null): AgentConfig {
  const agent = (settings as (SettingsModel & { agent?: Partial<AgentConfig> }) | null)?.agent ?? {};
  return { ...DEFAULT_AGENT_CONFIG, ...agent };
}

export function clampAgentConfig(patch: Partial<AgentConfig>, current: AgentConfig): AgentConfig {
  const next = { ...current, ...patch };
  next.maxToolOutputChars = Math.max(1000, Math.min(50000, Math.round(next.maxToolOutputChars || DEFAULT_AGENT_CONFIG.maxToolOutputChars)));
  next.stepBatch = Math.max(1, Math.min(500, Math.round(next.stepBatch || DEFAULT_AGENT_CONFIG.stepBatch)));
  next.maxTotalSteps = Math.max(next.stepBatch, Math.min(10000, Math.round(next.maxTotalSteps || DEFAULT_AGENT_CONFIG.maxTotalSteps)));
  next.historyWindowGroups = Math.max(1, Math.min(50, Math.round(next.historyWindowGroups || DEFAULT_AGENT_CONFIG.historyWindowGroups)));
  next.commandTimeoutSec = Math.max(5, Math.min(3600, Math.round(next.commandTimeoutSec || DEFAULT_AGENT_CONFIG.commandTimeoutSec)));
  return next;
}

export function mergeModels(preferred: string[], discovered: string[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const model of [...preferred, ...discovered]) {
    const trimmed = model.trim();
    if (!trimmed || seen.has(trimmed)) continue;
    seen.add(trimmed);
    out.push(trimmed);
  }
  return out;
}
