import { useEffect, useMemo, useRef, useState } from "react";
import { Scissors, X } from "lucide-react";
import { Workspace, errMessage } from "../../api/services";
import { dataToolSource, dataToolSourceProblem } from "../../state/slices/toolsSlice";
import { useStore } from "../../state/store";
import { useDialogFocus } from "../../hooks/useDialogFocus";
import DumpOutputForm from "./DumpOutputForm";
import { dumpOutputPath, dumpTableOutputPath } from "./dumpOutput";

type DumpSelection = { kind: "sql" | "csv"; table: string } | { kind: "split" };

// Shows the result of a Tools-menu utility (CSV schema, CSV→SQL, SQL-dump
// analysis) and offers the write actions (save SQL, extract/split a dump).
export default function ToolsModal() {
  const result = useStore((s) => s.toolResult);
  const source = useMemo(() => result && "rel" in result
    ? dataToolSource(useStore.getState, result.rel) : null, [result]);
  const sourceIssue = useStore((s) => {
    if (!result || !("rel" in result)) return "";
    if (source && !source.unchanged()) return "The source changed. Reopen data tools.";
    return dataToolSourceProblem(s, result.rel);
  });
  const busy = useStore((s) => s.toolBusy);
  const close = useStore((s) => s.closeToolResult);
  const writeCsvOutput = useStore((s) => s.writeCsvOutput);
  const writeDumpOutput = useStore((s) => s.writeDumpOutput);

  // Editable inputs for the CSV→SQL flow + selected columns for schema export.
  const [table, setTable] = useState("");
  const [sample, setSample] = useState<{ table: string; sql: string } | null>(null);
  const [previewError, setPreviewError] = useState("");
  const [csvOutput, setCsvOutput] = useState<"add" | "columns" | null>(null);
  const [selected, setSelected] = useState<string[]>([]);
  const [newCol, setNewCol] = useState("");
  const [newVal, setNewVal] = useState("");
  const [dumpSelection, setDumpSelection] = useState<DumpSelection | null>(null);
  const closeRef = useRef<HTMLButtonElement | null>(null);
  const dialogRef = useDialogFocus(!!result, close, closeRef);
  useEffect(() => {
    setDumpSelection(null);
    setCsvOutput(null);
    setSample(null);
    setPreviewError("");
    setNewCol("");
    setNewVal("");
    if (result?.kind === "sql") {
      setTable(result.table);
    } else if (result?.kind === "schema") {
      setSelected(result.schema.columns.map((c) => c.name));
    }
  }, [result]);

  const preview = async () => {
    if (result?.kind !== "sql" || sourceIssue) return;
    setPreviewError("");
    try {
      if (!source) return;
      await source.check();
      if (useStore.getState().toolResult !== result) return;
      const sql = await Workspace.PreviewCsvToSql(result.rel, table.trim(), true);
      if (source.current() && source.unchanged() && useStore.getState().toolResult === result) {
        setSample({ table: table.trim(), sql });
      }
    } catch (error) {
      if (useStore.getState().toolResult === result) setPreviewError(errMessage(error));
    }
  };

  const toggleCol = (name: string) =>
    setSelected((prev) => (prev.includes(name) ? prev.filter((n) => n !== name) : [...prev, name]));

  if (!result) return null;
  const current = result.kind === "sql" && (table.trim() === result.table
    ? result.sql : sample?.table === table.trim() ? sample.sql : "");

  return (
    <div className="modal-overlay" onMouseDown={close}>
      <div ref={dialogRef} className="modal toolsmodal" role="dialog" aria-modal="true" aria-label={result.title} onMouseDown={(e) => e.stopPropagation()}>
        <div className="toolsmodal__head">
          <span className="modal__title">{result.title}</span>
          <button ref={closeRef} className="icon-btn" title="Close" aria-label="Close" onClick={close}>
            <X size={15} aria-hidden focusable={false} />
          </button>
        </div>
        <div className="toolsmodal__body">
          {sourceIssue && <div className="dbq__error" role="alert">{sourceIssue}</div>}
          {result.kind === "error" && <div className="dbq__error">{result.message}</div>}

          {(result.kind === "schema" || result.kind === "sql") && (
            <p className="toolsmodal__meta">
              Exporting records the output path and source in <code>.novera/artifacts.json</code> in this workspace.
            </p>
          )}

          {result.kind === "schema" && (
            <>
              <div className="toolsmodal__meta">
                {result.schema.columns.length} columns · sampled {result.schema.rowsScanned.toLocaleString()} row
                {result.schema.rowsScanned === 1 ? "" : "s"}
                {result.schema.truncated ? "+" : ""}
                <button
                  className="btn toolsmodal__splitbtn"
                  disabled={busy || Boolean(sourceIssue) || selected.length === 0}
                  title="Write a new CSV keeping only the checked columns"
                  onClick={() => setCsvOutput("columns")}
                >
                  Export {selected.length} {selected.length === 1 ? "column" : "columns"} →
                </button>
              </div>
              <p className="toolsmodal__meta">The first row supplies column names. Exports keep the source delimiter and formulas. Output is UTF-8 with LF line endings.</p>
              <table className="toolsmodal__table">
                <thead>
                  <tr>
                    <th></th>
                    <th>Column</th>
                    <th>Type</th>
                    <th>Nulls</th>
                    <th>Examples</th>
                  </tr>
                </thead>
                <tbody>
                  {result.schema.columns.map((c, i) => (
                    <tr key={i}>
                      <td>
                        <input
                          type="checkbox"
                          checked={selected.includes(c.name)}
                          aria-label={`Include ${c.name}`}
                          onChange={() => toggleCol(c.name)}
                        />
                      </td>
                      <td>{c.name}</td>
                      <td className="toolsmodal__type">{c.type}</td>
                      <td>{c.null.toLocaleString()}</td>
                      <td className="toolsmodal__samples">{c.samples.join(", ")}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
              <div className="toolsmodal__form">
                <label>
                  Add column
                  <input value={newCol} spellCheck={false} placeholder="name" onChange={(e) => setNewCol(e.target.value)} />
                </label>
                <label>
                  Constant value
                  <input value={newVal} spellCheck={false} placeholder="(blank ok)" onChange={(e) => setNewVal(e.target.value)} />
                </label>
                <button
                  className="btn"
                  disabled={busy || Boolean(sourceIssue) || !newCol.trim()}
                  title="Write a new CSV with this constant column appended"
                  onClick={() => setCsvOutput("add")}
                >
                  Add column →
                </button>
              </div>
              {csvOutput && (
                <DumpOutputForm
                  key={csvOutput}
                  rel={result.rel}
                  initialOutput={result.rel.replace(/\.(csv|tsv)$/i, csvOutput === "add" ? "-plus.$1" : "-cols.$1")}
                  outputLabel="Output file"
                  submitLabel={csvOutput === "add" ? "Save with added column" : "Save selected columns"}
                  focusPath
                  disabled={Boolean(sourceIssue) || (csvOutput === "add" ? !newCol.trim() : !selected.length)}
                  write={(outRel) => csvOutput === "add"
                    ? writeCsvOutput({ kind: "add", rel: result.rel, outRel, name: newCol, value: newVal })
                    : writeCsvOutput({ kind: "columns", rel: result.rel, outRel,
                        columns: result.schema.columns.map((c) => c.name).filter((name) => selected.includes(name)) })}
                />
              )}
            </>
          )}

          {result.kind === "dump" && (
            <>
              <div className="toolsmodal__meta">
                {result.dump.tables.length} table{result.dump.tables.length === 1 ? "" : "s"} · {result.dump.createTables}{" "}
                CREATE · {result.dump.insertTables} INSERT
                {result.dump.copyBlocks > 0 ? ` · ${result.dump.copyBlocks} COPY` : ""}
                {result.dump.mysqldump ? " · mysqldump" : ""}
                {result.dump.truncated ? " · scan capped" : ""}
                {result.dump.tables.length > 0 && (
                  <button className="btn toolsmodal__splitbtn" disabled={busy} onClick={() => setDumpSelection({ kind: "split" })}>
                    <Scissors size={13} /> Split all to files
                  </button>
                )}
              </div>
              <p className="toolsmodal__meta">SQL extracts omit session settings. Check charset and time zone before importing. CSV supports plain MySQL INSERT values and PostgreSQL text COPY. NULL is written as {"\\N"}. Formula cells remain unchanged.</p>
              {dumpSelection && !sourceIssue && (
                <DumpOutputForm
                  key={dumpSelection.kind === "split" ? "split" : `${dumpSelection.kind}:${dumpSelection.table}`}
                  rel={result.rel}
                  initialOutput={dumpSelection.kind === "split"
                    ? dumpOutputPath(result.rel, "split")
                    : dumpTableOutputPath(result.rel, dumpSelection.table, dumpSelection.kind)}
                  outputLabel={dumpSelection.kind === "split" ? "Output folder" : "Output file"}
                  submitLabel={dumpSelection.kind === "split"
                    ? "Split dump"
                    : `Extract ${dumpSelection.table} as ${dumpSelection.kind.toUpperCase()}`}
                  focusPath
                  write={(outRel) => writeDumpOutput({ ...dumpSelection, rel: result.rel, outRel })}
                />
              )}
              <table className="toolsmodal__table">
                <thead>
                  <tr>
                    <th>Table</th>
                    <th>CREATE</th>
                    <th>INSERT / COPY</th>
                    <th></th>
                  </tr>
                </thead>
                <tbody>
                  {result.dump.tables.map((t, i) => (
                    <tr key={i}>
                      <td>{t.name}</td>
                      <td>{t.createOffset >= 0 ? "✓" : "—"}</td>
                      <td>{t.insertOffset >= 0 ? "✓" : "—"}</td>
                      <td className="toolsmodal__rowactions">
                        <button className="btn btn--link" disabled={busy} title="Copy this table's statements to a .sql file" onClick={() => setDumpSelection({ kind: "sql", table: t.name })}>
                          .sql
                        </button>
                        <button className="btn btn--link" disabled={busy || t.insertOffset < 0} title={t.insertOffset < 0 ? "No INSERT or COPY data found" : "Export plain INSERT or COPY rows as CSV"} onClick={() => setDumpSelection({ kind: "csv", table: t.name })}>
                          .csv
                        </button>
                      </td>
                    </tr>
                  ))}
                  {result.dump.tables.length === 0 && (
                    <tr>
                      <td colSpan={4} className="dbq__empty">
                        No tables found.
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            </>
          )}

          {result.kind === "sql" && (
            <>
              <div className="toolsmodal__form">
                <label>
                  Table
                  <input value={table} spellCheck={false} onChange={(e) => { setTable(e.target.value); setPreviewError(""); }} />
                </label>
                {!current && <button className="btn" disabled={busy || Boolean(sourceIssue) || !table.trim()} onClick={() => void preview()}>Update preview</button>}
              </div>
              <DumpOutputForm
                key={result.rel}
                rel={result.rel}
                initialOutput={result.out}
                outputLabel="Output file"
                submitLabel="Save .sql"
                disabled={Boolean(sourceIssue) || !current}
                write={(outRel) => writeCsvOutput({ kind: "sql", rel: result.rel, outRel, table: table.trim() })}
              />
              <p className="toolsmodal__meta">MySQL preview · up to 50 rows. Row 1 supplies column names. New columns use LONGTEXT. Use an empty table with MySQL backslash escapes enabled.</p>
              {previewError && <div role="alert" className="dbq__error">{previewError}</div>}
              {current && <pre className="toolsmodal__sql">{current}</pre>}
            </>
          )}
        </div>
      </div>
    </div>
  );
}
