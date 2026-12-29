import { useEffect, useState } from "react";
import { BigFile, errMessage } from "../../../api/services";

type Comparison = Awaited<ReturnType<typeof BigFile.GetDiffWindow>>;

export default function StagedComparison({ fileId, start }: { fileId: string; start: number }) {
  const [open, setOpen] = useState(false);
  const [data, setData] = useState<Comparison | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!open) return;
    let current = true;
    setData(null);
    setError("");
    void BigFile.GetDiffWindow(fileId, start, 256 * 1024)
      .then((page) => { if (current) setData(page); })
      .catch((cause) => { if (current) setError(errMessage(cause)); });
    return () => { current = false; };
  }, [fileId, open, start]);

  return (
    <details className="bfv__comparison" onToggle={(event) => setOpen(event.currentTarget.open)}>
      <summary>Compare the last edited window</summary>
      {error && <span role="alert">{error}</span>}
      {open && !error && !data && <span role="status">Loading comparison…</span>}
      {open && data && (
        <div>
          <section>Original · byte {data.originalStartByte.toLocaleString()}<pre>{data.original}</pre></section>
          <section>Edited · byte {data.editedStartByte.toLocaleString()}<pre>{data.edited}</pre></section>
        </div>
      )}
    </details>
  );
}
