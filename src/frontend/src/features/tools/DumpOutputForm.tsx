import { useState, type FormEvent } from "react";
import { useStore } from "../../state/store";
import { displayPath } from "../../lib/workspace/displayPath";
import type { DumpOutputFeedback } from "../../state/slices/toolsSlice";

export default function DumpOutputForm({ rel, initialOutput, outputLabel, submitLabel, focusPath, disabled, write }: {
  rel: string;
  initialOutput: string;
  outputLabel: string;
  submitLabel: string;
  focusPath?: boolean;
  disabled?: boolean;
  write: (outRel: string) => Promise<DumpOutputFeedback | null>;
}) {
  const root = useStore((state) => state.root);
  const busy = useStore((state) => state.toolBusy);
  const [outRel, setOutRel] = useState(initialOutput);
  const [feedback, setFeedback] = useState<DumpOutputFeedback | null>(null);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (busy || disabled || !outRel.trim()) return;
    setFeedback(null);
    setFeedback(await write(outRel));
  };

  return (
    <form onSubmit={(event) => void submit(event)}>
      <div className="toolsmodal__meta" style={{ overflowWrap: "anywhere", whiteSpace: "pre-wrap" }}>
        <div>Source <code><bdi>{displayPath(root, rel)}</bdi></code></div>
        {outRel.trim() && <div>Destination <code><bdi>{displayPath(root, outRel)}</bdi></code></div>}
      </div>
      <div className="toolsmodal__meta">
        Choose a workspace-relative destination for the new output. Novera records outputs in <code>.novera/artifacts.json</code>.
      </div>
      <div className="toolsmodal__form">
        <label>
          {outputLabel}
          <input autoFocus={focusPath} value={outRel} disabled={busy} spellCheck={false} onChange={(event) => setOutRel(event.target.value)} />
        </label>
        <button type="submit" className="btn btn--primary" disabled={busy || disabled || !outRel.trim()}>
          {busy ? "Writing…" : submitLabel}
        </button>
      </div>
      {feedback && (
        <div
          role={feedback.kind === "error" ? "alert" : "status"}
          className={feedback.kind === "error" ? "dbq__error" : "toolsmodal__meta"}
          style={{ overflowWrap: "anywhere", whiteSpace: "pre-wrap" }}
        >
          {feedback.message}
        </div>
      )}
    </form>
  );
}
