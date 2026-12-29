import { themePreference } from "../../lib/theme";
import { useStore } from "../../state/store";
import { commitNumber } from "./commitNumber";

const themes = [
  ["light", "Light"],
  ["dark", "Dark"],
  ["system", "System"],
] as const;

export default function InterfaceSettings() {
  const settings = useStore((s) => s.settings);
  const savePreference = useStore((s) => s.savePreference);
  const setUIFontSize = useStore((s) => s.setUIFontSize);
  if (!settings) return null;
  const fontSize = settings.uiFontSize || 13;

  return (
    <section className="settingsv__group">
      <h3>Interface</h3>
      <div className="settingsv__row">
        <div>
          Theme
          <p className="settingsv__note">System follows your device.</p>
        </div>
        <div className="settingsv__themes" role="radiogroup" aria-label="Theme">
          {themes.map(([value, label]) => (
            <label key={value}>
              <input
                type="radio"
                name="theme"
                value={value}
                checked={themePreference(settings.theme) === value}
                onChange={() => void savePreference({ theme: value })}
              />
              <span>{label}</span>
            </label>
          ))}
        </div>
      </div>
      <label className="settingsv__row">
        <span>
          UI font size
          <small className="settingsv__note">Scales sidebars, tabs and panels.</small>
        </span>
        <span className="settingsv__unit">
          <input
            aria-label="UI font size"
            key={settings.uiFontSize}
            type="number"
            min={10}
            max={20}
            defaultValue={fontSize}
            onBlur={(event) => commitNumber(event.currentTarget, fontSize, (size) => void setUIFontSize(size))}
          />
          px
        </span>
      </label>
    </section>
  );
}
