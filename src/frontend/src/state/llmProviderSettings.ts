import { stripUrlCredentials } from "../lib/security/urlCredentials";
import { DEFAULT_OLLAMA_MODELS } from "./settingsState";
import type { LLMConfig } from "./storeTypes";

export const LLM_PROVIDER_DEFAULTS = {
  ollama: { baseURL: "http://localhost:11434/v1", model: DEFAULT_OLLAMA_MODELS[0] },
  openai: { baseURL: "https://api.openai.com/v1", model: "" },
  custom: { baseURL: "", model: "" },
};

export const DEFAULT_LLM_TIMEOUT_SECONDS = 1800;
export const MIN_LLM_TIMEOUT_SECONDS = 30;
export const MAX_LLM_TIMEOUT_SECONDS = 21600;
export const REMOVE_KEY_BEFORE_SWITCH = "Remove the saved API key before changing the provider or origin.";

export type LLMConfigPatch = Partial<Pick<LLMConfig, "provider" | "baseURL" | "model" | "requestTimeoutSec">>;
type Endpoint = Pick<LLMConfig, "provider" | "baseURL">;

export function isLLMProvider(provider: string): provider is keyof typeof LLM_PROVIDER_DEFAULTS {
  return Object.hasOwn(LLM_PROVIDER_DEFAULTS, provider);
}

export function normalizedLLMBaseURL(value: string): string {
  return stripUrlCredentials(value.trim());
}

function endpointAuthority(value: string): { protocol: string; authority: string } | null {
  const raw = value.trim();
  const match = /^(https?):\/\/([^/?#]+)/i.exec(raw);
  if (!match || /[\\\s\p{Cc}]|%(?![0-9a-f]{2})/iu.test(raw)) return null;
  try {
    const parsed = new URL(raw);
    if (!parsed.hostname) return null;
    // Keep the explicit port spelling. Go's URL.Host preserves :443 and :80
    // while the browser's URL.origin drops them.
    return { protocol: match[1].toLowerCase(), authority: match[2].toLowerCase() };
  } catch {
    return null;
  }
}

export function validLLMBaseURL(baseURL: string): boolean {
  return endpointAuthority(normalizedLLMBaseURL(baseURL)) !== null;
}

export function sameLLMEndpoint(first: Endpoint, second: Endpoint): boolean {
  return first.provider === second.provider && first.baseURL.trim().replace(/\/+$/, "") === second.baseURL.trim().replace(/\/+$/, "");
}

export function sameLLMCredentialScope(first: Endpoint, second: Endpoint): boolean {
  if (first.provider.trim().toLowerCase() !== second.provider.trim().toLowerCase()) return false;
  const left = endpointAuthority(first.baseURL);
  const right = endpointAuthority(second.baseURL);
  return left !== null && right !== null && left.protocol === right.protocol && left.authority === right.authority;
}

export function mergeLLMConfig(current: LLMConfig, patch: LLMConfigPatch): LLMConfig {
  const provider = patch.provider ?? current.provider;
  const changedProvider = provider !== current.provider;
  const preset = isLLMProvider(provider) ? LLM_PROVIDER_DEFAULTS[provider] : LLM_PROVIDER_DEFAULTS.custom;
  const baseURL = normalizedLLMBaseURL(patch.baseURL ?? (changedProvider ? preset.baseURL : current.baseURL));
  const model = patch.model !== undefined
    ? patch.model.trim()
    : sameLLMEndpoint(current, { provider, baseURL }) ? current.model : "";
  return {
    ...current,
    provider,
    baseURL,
    model: model || preset.model,
    requestTimeoutSec: patch.requestTimeoutSec ?? current.requestTimeoutSec,
  };
}

export function llmConfigError(config: LLMConfig): string | null {
  if (!isLLMProvider(config.provider)) return "Choose an AI provider.";
  if (!validLLMBaseURL(config.baseURL)) return "Enter an HTTP or HTTPS base URL with a host.";
  const timeout = config.requestTimeoutSec;
  if (!Number.isInteger(timeout) || timeout < MIN_LLM_TIMEOUT_SECONDS || timeout > MAX_LLM_TIMEOUT_SECONDS) {
    return `Enter a request timeout from ${MIN_LLM_TIMEOUT_SECONDS} to ${MAX_LLM_TIMEOUT_SECONDS} seconds.`;
  }
  return null;
}
