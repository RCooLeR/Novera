import { Monitor, Moon, Sun } from "lucide-react";
import { startupTheme, themePreference } from "../../lib/theme";
import { useStore } from "../../state/store";

export default function ThemeSelect() {
  const settings = useStore((s) => s.settings);
  const error = useStore((s) => s.settingsError);
  const savePreference = useStore((s) => s.savePreference);
  const value = themePreference(settings?.theme ?? startupTheme);
  const Icon = value === "system" ? Monitor : value === "light" ? Sun : Moon;

  return (
    <label className="theme-select no-drag">
      <Icon size={15} aria-hidden="true" />
      <select
        aria-label="Theme"
        disabled={!settings || !!error}
        value={value}
        onChange={(event) => void savePreference({ theme: themePreference(event.target.value) })}
      >
        <option value="system">System</option>
        <option value="light">Light</option>
        <option value="dark">Dark</option>
      </select>
    </label>
  );
}
