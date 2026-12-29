import { useRef, useState } from "react";
import { Loader2, Square } from "lucide-react";
import { BigFile, errMessage } from "../../api/services";
import { bigFileJobProgressLabel, type ActiveBigFileJob } from "../../lib/bigfile/bigFileJobState";
import { useStore } from "../../state/store";

export default function DataToolsJob({ job }: { job: ActiveBigFileJob }) {
  const switching = useStore((s) => s.workspaceTransitioning);
  const requested = useRef(false);
  const [canceling, setCanceling] = useState(false);
  const [error, setError] = useState("");
  const progress = bigFileJobProgressLabel(job);

  async function cancel() {
    if (requested.current || useStore.getState().bigFileJob?.id !== job.id) return;
    requested.current = true;
    setCanceling(true);
    setError("");
    try {
      await BigFile.CancelJob(job.id);
    } catch (cause) {
      requested.current = false;
      setCanceling(false);
      setError(errMessage(cause));
    }
  }

  return (
    <div className="jobs__item">
      <div className="jobs__row jobs__row--running">
        <Loader2 size={13} className="spin" aria-hidden="true" />
        <span className="jobs__kind">Data Tools</span>
        <span className="jobs__title" title={job.title}>{job.title}</span>
        <span className="jobs__dur" title={job.note || progress}>{canceling ? "Canceling…" : progress}</span>
      </div>
      <button
        type="button"
        className="icon-btn jobs__cancel"
        aria-label={"Cancel " + job.title}
        title="Cancel job"
        disabled={switching || canceling}
        onClick={() => void cancel()}
      >
        <Square size={12} />
      </button>
      {error && <div className="jobs__error" role="alert">{error}</div>}
    </div>
  );
}
