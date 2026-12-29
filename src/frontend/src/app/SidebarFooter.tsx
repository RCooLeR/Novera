import { Moon, Settings, Sun } from "lucide-react";
import { ThemeSelect } from "../features/settings";
import { useResolvedTheme } from "../hooks/useResolvedTheme";
import { useStore } from "../state/store";

export default function SidebarFooter({ compact = false }: { compact?: boolean }) {
  const openSettings = useStore((s) => s.openSettings);
  const model = useStore((s) => s.settings?.llm.model);
  const loading = useStore((s) => s.modelsLoading);
  const failed = useStore((s) => !!s.modelsError || !!s.settingsError);
  const listed = useStore((s) => s.modelsLoaded && s.models.includes(s.settings?.llm.model ?? ""));
  const canChange = useStore((s) => !!s.settings && !s.settingsError);
  const savePreference = useStore((s) => s.savePreference);
  const next = useResolvedTheme() === "dark" ? "light" : "dark";
  const Icon = next === "dark" ? Moon : Sun;
  const status = failed ? "Check settings" : loading ? "Checking…" : listed ? "Listed" : "Unverified";
  const label = model ? `${model} · ${status}` : "Choose a model";

  return (
    <div className="sidebar-footer">
      <button
        className="sidebar-footer__model"
        aria-label={label}
        title={label}
        aria-haspopup="dialog"
        data-state={failed ? "error" : listed ? "listed" : "unknown"}
        onClick={openSettings}
      >
        <span className="sidebar-footer__dot" />
        {!compact && <><bdi>{model || "Choose a model"}</bdi>{model && <small>{status}</small>}</>}
      </button>
      <button className="sidebar-footer__settings" aria-haspopup="dialog" aria-label="Settings" title="Settings" onClick={openSettings}>
        <Settings size={16} aria-hidden="true" /> {!compact && "Settings"}
      </button>
      {compact ? (
        <button
          className="sidebar-footer__theme"
          title={`Switch to ${next} theme`}
          aria-label={`Switch to ${next} theme`}
          disabled={!canChange}
          onClick={() => void savePreference({ theme: next })}
        >
          <Icon size={16} aria-hidden="true" />
        </button>
      ) : <ThemeSelect />}
    </div>
  );
}
