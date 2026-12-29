import { useSyncExternalStore } from "react";
import { prefersDark, resolveTheme, startupTheme, subscribeTheme, themePreference } from "../lib/theme";
import { useStore } from "../state/store";

const noSubscription = () => () => {};

export function useResolvedTheme() {
  const preference = useStore((state) => themePreference(state.settings?.theme ?? startupTheme));
  const dark = useSyncExternalStore(preference === "system" ? subscribeTheme : noSubscription, prefersDark);
  return resolveTheme(preference, dark);
}
