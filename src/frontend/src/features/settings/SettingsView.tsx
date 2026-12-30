import { agentConfigFromSettings, useStore } from "../../state/store";
import ProviderSettings from "./ProviderSettings";
import InterfaceSettings from "./InterfaceSettings";
import IndexCacheSettings from "./IndexCacheSettings";
import { commitNumber } from "./commitNumber";

export default function SettingsView({ onProviderDraftChange }: { onProviderDraftChange?: (dirty: boolean) => void }) {
  const settings = useStore((s) => s.settings);
  const settingsError = useStore((s) => s.settingsError);
  const saveEditorConfig = useStore((s) => s.saveEditorConfig);
  const saveAgentConfig = useStore((s) => s.saveAgentConfig);
  const retrySettings = useStore((s) => s.retrySettings);
  const busy = useStore((s) => s.llmConfigSaving || s.workspaceTransitioning || s.chatStreaming || s.taskSwitching);
  const error = settingsError && (
    <div className="settingsv__error" role="alert">
      <span>{settingsError}</span>
      <button type="button" className="btn" disabled={busy} onClick={() => void retrySettings()}>Retry</button>
    </div>
  );

  if (!settings) return error || <div className="settingsv__empty">Loading…</div>;
  const ed = settings.editor;
  const llm = settings.llm;
  const agent = agentConfigFromSettings(settings);

  return (
    <div className="settingsv" onKeyDown={(event) => {
      if (event.key === "Enter" && event.target instanceof HTMLInputElement && event.target.type === "number") {
        event.preventDefault();
        event.target.blur();
      }
    }}>
      {error}
      <fieldset className="settingsv__fields" disabled={Boolean(settingsError)}>
        <div className="settingsv__columns">
          <div className="settingsv__column">
            <InterfaceSettings />
            <section className="settingsv__group">
              <h3>Editor</h3>
              <label className="settingsv__row">
                <span>Font size</span>
                <input
                  key={`fs-${ed.fontSize}`}
                  type="number"
                  min={9}
                  max={28}
                  defaultValue={ed.fontSize}
                  onBlur={(e) => commitNumber(e.currentTarget, ed.fontSize, (fontSize) => void saveEditorConfig({ fontSize }))}
                />
              </label>
              <label className="settingsv__row">
                <span>Tab size</span>
                <input
                  key={`ts-${ed.tabSize}`}
                  type="number"
                  min={1}
                  max={8}
                  defaultValue={ed.tabSize}
                  onBlur={(e) => commitNumber(e.currentTarget, ed.tabSize, (tabSize) => void saveEditorConfig({ tabSize }))}
                />
              </label>
              <label className="settingsv__row settingsv__check">
                <input type="checkbox" checked={ed.wordWrap} onChange={(e) => void saveEditorConfig({ wordWrap: e.target.checked })} />
                <span>Word wrap</span>
              </label>
              <label className="settingsv__row settingsv__check">
                <input type="checkbox" checked={ed.minimap} onChange={(e) => void saveEditorConfig({ minimap: e.target.checked })} />
                <span>Minimap</span>
              </label>
              <label className="settingsv__row settingsv__check">
                <input
                  type="checkbox"
                  checked={ed.formatOnSave}
                  onChange={(e) => void saveEditorConfig({ formatOnSave: e.target.checked })}
                />
                <span>Format on save</span>
              </label>
            </section>
            <IndexCacheSettings />
          </div>
          <div className="settingsv__column">
            <ProviderSettings
              key={JSON.stringify([llm.provider, llm.baseURL, llm.model, llm.requestTimeoutSec])}
              llm={llm}
              onDraftChange={onProviderDraftChange}
            />

            <section className="settingsv__group">
              <h3>Agent runtime</h3>
              <label className="settingsv__row">
                <span>Tool output chars</span>
                <input
                  key={`agent-output-${agent.maxToolOutputChars}`}
                  type="number"
                  min={1000}
                  max={50000}
                  step={500}
                  defaultValue={agent.maxToolOutputChars}
                  onBlur={(e) => commitNumber(e.currentTarget, agent.maxToolOutputChars, (maxToolOutputChars) => void saveAgentConfig({ maxToolOutputChars }))}
                />
              </label>
              <label className="settingsv__row">
                <span>Step batch</span>
                <input
                  key={`agent-batch-${agent.stepBatch}`}
                  type="number"
                  min={1}
                  max={500}
                  defaultValue={agent.stepBatch}
                  onBlur={(e) => commitNumber(e.currentTarget, agent.stepBatch, (stepBatch) => void saveAgentConfig({ stepBatch }))}
                />
              </label>
              <label className="settingsv__row">
                <span>Max steps</span>
                <input
                  key={`agent-steps-${agent.maxTotalSteps}`}
                  type="number"
                  min={agent.stepBatch}
                  max={10000}
                  defaultValue={agent.maxTotalSteps}
                  onBlur={(e) => commitNumber(e.currentTarget, agent.maxTotalSteps, (maxTotalSteps) => void saveAgentConfig({ maxTotalSteps }))}
                />
              </label>
              <label className="settingsv__row">
                <span>History window</span>
                <input
                  key={`agent-history-${agent.historyWindowGroups}`}
                  type="number"
                  min={1}
                  max={50}
                  defaultValue={agent.historyWindowGroups}
                  onBlur={(e) => commitNumber(e.currentTarget, agent.historyWindowGroups, (historyWindowGroups) => void saveAgentConfig({ historyWindowGroups }))}
                />
              </label>
              <label className="settingsv__row">
                <span>Command timeout</span>
                <input
                  key={`agent-cmd-${agent.commandTimeoutSec}`}
                  type="number"
                  min={5}
                  max={3600}
                  defaultValue={agent.commandTimeoutSec}
                  onBlur={(e) => commitNumber(e.currentTarget, agent.commandTimeoutSec, (commandTimeoutSec) => void saveAgentConfig({ commandTimeoutSec }))}
                />
              </label>
              <div className="settingsv__note">Tuning for slow local models and long-running agent work.</div>
            </section>
          </div>
        </div>
      </fieldset>
    </div>
  );
}
