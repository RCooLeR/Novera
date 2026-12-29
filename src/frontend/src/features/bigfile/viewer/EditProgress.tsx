import { useRef, useState } from "react";
import { BigFile, errMessage } from "../../../api/services";
import { formatBytes, type ActiveBigFileJob } from "../../../lib/bigfile/bigFileJobState";
import { useStore } from "../../../state/store";

export default function EditProgress({ fileId }: { fileId: string }) {
  const job = useStore((state) => state.bigFileJob);
  if (!fileId || job?.fileId !== fileId) return null;
  const preparing = job.kind === "source-verification" && job.title === "Prepare editing";
  const copying = job.kind === "transform" && job.title === "Save edited copy";
  const indexing = job.kind === "line-index" && job.title === "Build line index";
  if (!preparing && !copying && !indexing) return null;
  return <EditJob key={job.id} job={job} />;
}

function EditJob({ job }: { job: ActiveBigFileJob }) {
  const submitted = useRef(false);
  const [canceling, setCanceling] = useState(false);
  const [error, setError] = useState("");
  async function cancel() {
    if (submitted.current || useStore.getState().bigFileJob?.id !== job.id) return;
    submitted.current = true;
    setCanceling(true);
    setError("");
    try {
      await BigFile.CancelJob(job.id);
    } catch (cause) {
      submitted.current = false;
      setCanceling(false);
      setError(errMessage(cause));
    }
  }
  return (
    <div className="bfv__editbanner">
      <span>{job.title}{job.note && " · " + job.note}</span>
      {job.total > 0 ? (
        <>
          <progress aria-label={job.title} value={job.completed} max={job.total} />
          <span>{formatBytes(job.completed)} / {formatBytes(job.total)}</span>
        </>
      ) : <progress aria-label={job.title} />}
      <button type="button" className="btn" disabled={canceling} onClick={() => void cancel()}>
        {canceling ? "Canceling…" : "Cancel"}
      </button>
      {error && <span role="alert">{error}</span>}
    </div>
  );
}
