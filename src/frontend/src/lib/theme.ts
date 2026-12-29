export type ResolvedTheme = "light" | "dark";
export type ThemePreference = ResolvedTheme | "system";

export function themePreference(value: unknown): ThemePreference {
  return value === "dark" || value === "light" ? value : "system";
}

export function resolveTheme(preference: ThemePreference, dark: boolean): ResolvedTheme {
  return preference === "system" ? (dark ? "dark" : "light") : preference;
}

// The window supplies only the saved preference at startup. Once settings
// load, they own the choice for the rest of the session.
export const startupTheme = themePreference(
  typeof window === "undefined" ? null : new URLSearchParams(window.location.search).get("theme"),
);

const media = typeof window === "undefined" ? undefined : window.matchMedia?.("(prefers-color-scheme: dark)");

export function prefersDark() {
  return media?.matches ?? false;
}

export function subscribeTheme(listener: () => void) {
  media?.addEventListener("change", listener);
  return () => media?.removeEventListener("change", listener);
}
