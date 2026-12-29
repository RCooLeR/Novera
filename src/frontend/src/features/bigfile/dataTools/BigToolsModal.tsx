import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Loader2, X } from "lucide-react";
import { parseBigFileJobStart } from "../../../app/bridgeEvents";
import { BigFile, errMessage } from "../../../api/services";
import type { TransformResult } from "../../../api/services";
import { checkDataToolSession, dataToolSourceProblem } from "../../../state/slices/toolsSlice";
import { useStore } from "../../../state/store";
import { useDialogFocus } from "../../../hooks/useDialogFocus";
import { sqlReplaceUnavailableReason } from "./sqlReplaceCapability";
import { bigFileJobProgressLabel, formatBytes } from "../../../lib/bigfile/bigFileJobState";
import {
  BIG_TOOLS_WARNING_DOM_LIMIT,
  isValidBigToolsCsvDelimiter,
  normalizeBigToolsCsvInspect,
  normalizeBigToolsCsvSchema,
  normalizeBigToolsSqlTables,
  type BigToolsCsvInspect,
  type BigToolsSqlTable,
} from "./bigToolsPresentation";
import {
  BigToolsRequestGate,
  bigToolsFileKind,
  bigToolsSqlAvailability,
  unsupportedBigToolsTypeMessage,
  type BigToolsFileKind,
} from "./bigToolsOwnership";

import CsvTools from "./CsvTools";
import SqlTools from "./SqlTools";

import "./dataTools.css";

/* ---------------------------------------------------------------------------
 * BigToolsModal — the ported Quarry CSV/SQL toolset, surfaced for the active
 * file. Owns one open even when the viewer shares the same session ID,
 * inspects CSV delimiter/columns immediately, and
 * analyzes SQL tables only when requested. The bound *ViaDialog transforms each
 * write a NEW file to a path the user picks; the source is never mutated.
 * ------------------------------------------------------------------------- */

const DELIMS = [
  { label: "Comma ,", val: "," },
  { label: "Tab ⇥", val: "\t" },
  { label: "Semicolon ;", val: ";" },
  { label: "Pipe |", val: "|" },
  { label: "Space", val: " " },
];
function baseName(p: string): string {
  return p.replace(/\\/g, "/").split("/").filter(Boolean).pop() ?? p;
}

export default function BigToolsModal() {
  const target = useStore((s) => s.dataTools);
  const close = useStore((s) => s.closeDataTools);
  const root = useStore((s) => s.root);
  const setStatus = useStore((s) => s.setStatus);
  const refreshTree = useStore((s) => s.refreshTree);
  const activeJob = useStore((s) => s.bigFileJob);

  const rel = target?.rel ?? "";
  const sourceIssue = useStore((s) => target ? dataToolSourceProblem(s, rel) : "");

  const [ownedTarget, setOwnedTarget] = useState<{ rel: string } | null>(null);
  const [ownedRoot, setOwnedRoot] = useState("");
  const [fileId, setFileId] = useState("");
  const [fileInfo, setFileInfo] = useState("");
  const [csvReadOnly, setCsvReadOnly] = useState(false);
  const [formatChoice, setFormatChoice] = useState<{ target: typeof target; kind: "csv" | "sql" }>();
  const textFile = /\.(txt|text)$/i.test(rel);
  const selectedFormat = textFile && formatChoice?.target === target ? formatChoice?.kind : undefined;
  const [fileKind, setFileKind] = useState<BigToolsFileKind>("pending");
  const [ready, setReady] = useState(false);
  const [loading, setLoading] = useState(true);
  const [schemaLoading, setSchemaLoading] = useState(false);
  const [schemaReady, setSchemaReady] = useState(false);
  const [analysisLoading, setAnalysisLoading] = useState(false);
  const [analysisReady, setAnalysisReady] = useState(false);
  const [busy, setBusy] = useState(false);
  const [canceling, setCanceling] = useState(false);
  const [err, setErr] = useState("");
  const [result, setResult] = useState("");

  // CSV context
  const [delim, setDelim] = useState(",");
  const [hasHeader, setHasHeader] = useState(true);
  const [sourceGeneration, setSourceGeneration] = useState(0);
  const [columns, setColumns] = useState<string[]>([]);
  const [csvInspect, setCsvInspect] = useState<BigToolsCsvInspect | null>(null);
  const [schemaWarnings, setSchemaWarnings] = useState<string[]>([]);
  // SQL context
  const [tables, setTables] = useState<BigToolsSqlTable[]>([]);
  const [sqlReplaceReason, setSqlReplaceReason] = useState("");

  // Harvest
  const [harvestPat, setHarvestPat] = useState("");
  const [harvestCi, setHarvestCi] = useState(true);
  const closeRef = useRef<HTMLButtonElement | null>(null);
  const requestGate = useRef(new BigToolsRequestGate());
  const activeJobRef = useRef(activeJob);
  const currentTargetRef = useRef(target);
  const currentRootRef = useRef(root);
  const currentCsvConfigurationRef = useRef("");
  const currentCsvGenerationRef = useRef(0);
  const loadedSchemaKey = useRef("");
  const csvConfigurationKey = `${delim}\0${hasHeader}`;
  const targetStateCurrent = ownedTarget === target && ownedRoot === root;
  const visibleFileKind = targetStateCurrent ? fileKind : "pending";
  const isCsv = visibleFileKind === "csv";
  const isSql = visibleFileKind === "sql";
  const activeTargetJob =
    targetStateCurrent && activeJob && fileId && activeJob.fileId === fileId ? activeJob : null;
  const jobBusy = (targetStateCurrent && (busy || analysisLoading)) || activeJob !== null;
  const closeBusy =
    (targetStateCurrent && (busy || analysisLoading)) || activeTargetJob !== null;
  const csvWarnings = useMemo(
    () => Array.from(new Set([...(csvInspect?.warnings ?? []), ...schemaWarnings])),
    [csvInspect, schemaWarnings],
  );
  const renderedCsvWarnings = csvWarnings.slice(0, BIG_TOOLS_WARNING_DOM_LIMIT);
  const omittedCsvWarnings = csvWarnings.length - renderedCsvWarnings.length;
  const delimiterOptions = useMemo(() => {
    const candidates = (csvInspect?.candidates ?? [])
      .filter((candidate) => isValidBigToolsCsvDelimiter(candidate.delimiter))
      .map((candidate) => ({
        val: candidate.delimiter,
        label: `${candidate.name || JSON.stringify(candidate.delimiter)} (${candidate.columns} columns, score ${candidate.score.toFixed(2)})`,
      }));
    const options = [...candidates, ...DELIMS].filter(
      (option, index, all) => all.findIndex((other) => other.val === option.val) === index,
    );
    if (isValidBigToolsCsvDelimiter(delim) && !options.some((option) => option.val === delim)) {
      options.unshift({ val: delim, label: `Configured ${JSON.stringify(delim)}` });
    }
    return options;
  }, [csvInspect, delim]);
  useLayoutEffect(() => {
    activeJobRef.current = activeJob;
    currentTargetRef.current = target;
    currentRootRef.current = root;
    currentCsvConfigurationRef.current = csvConfigurationKey;
    currentCsvGenerationRef.current = sourceGeneration;
  }, [activeJob, csvConfigurationKey, root, sourceGeneration, target]);
  const requestClose = useCallback(() => {
    if (!closeBusy) close();
  }, [closeBusy, close]);
  const dialogRef = useDialogFocus(!!target, requestClose, closeRef);

  useEffect(() => {
    if (!target) return;
    const abs = root ? `${root}/${target.rel}` : target.rel;
    const targetEpoch = requestGate.current.beginTarget();
    const requestedTarget = target;
    const requestedRoot = root;
    const ownsTarget = () =>
      requestGate.current.isTargetCurrent(targetEpoch) &&
      currentTargetRef.current === requestedTarget &&
      currentRootRef.current === requestedRoot;
    let openedId = "";
    loadedSchemaKey.current = "";
    setOwnedTarget(target);
    setOwnedRoot(root);
    setLoading(true);
    setSchemaLoading(false);
    setSchemaReady(false);
    setAnalysisLoading(false);
    setAnalysisReady(false);
    setReady(false);
    setFileKind("pending");
    setCsvReadOnly(false);
    setFileId("");
    setBusy(false);
    setCanceling(false);
    setErr("");
    setResult("");
    setColumns([]);
    setSourceGeneration(0);
    setCsvInspect(null);
    setSchemaWarnings([]);
    setTables([]);
    setSqlReplaceReason("");
    BigFile.OpenFile(abs)
      .then(async (m) => {
        if (!ownsTarget()) {
          void BigFile.CloseFile(m.fileId);
          return;
        }
        openedId = m.fileId;
        await checkDataToolSession(m.fileId);
        if (!ownsTarget()) return;
        const detectedKind = !m.binary && selectedFormat ? selectedFormat : bigToolsFileKind(m.detected);
        setFileKind(detectedKind);
        if (detectedKind === "unsupported") {
          if (!textFile || m.binary) setErr(unsupportedBigToolsTypeMessage(m.detected));
          return;
        }
        if (detectedKind === "sql" && (m.binary || m.encoding.toUpperCase() !== "UTF-8")) {
          throw new Error("SQL tools require a UTF-8 text dump. Convert a copy first.");
        }
        setFileId(m.fileId);
        setFileInfo([formatBytes(m.size), m.encoding].filter(Boolean).join(" · "));
        if (detectedKind === "csv") {
          setCsvReadOnly(m.binary || m.encodingRequiresConfirmation || Boolean(m.encodingOverride) ||
            !/^(UTF-8|ASCII|US-ASCII)$/i.test(m.encoding));
          const ins = normalizeBigToolsCsvInspect(await BigFile.CsvInspect(m.fileId));
          if (!ownsTarget()) return;
          const d = /\.tsv$/i.test(target.rel) ? "\t" : ins.delimiter || ",";
          setSourceGeneration(ins.generation);
          setCsvInspect(ins);
          setDelim(d);
          setHasHeader(ins.hasHeader);
          // Schema is loaded in the configuration effect, so a failed guess
          // still leaves the delimiter and header controls available.
          setReady(true);
        } else {
          setSqlReplaceReason(sqlReplaceUnavailableReason(m));
          setReady(true);
        }
      })
      .catch((e) => {
        if (ownsTarget()) setErr(errMessage(e));
      })
      .finally(() => {
        if (ownsTarget()) setLoading(false);
      });
    return () => {
      requestGate.current.invalidateTarget();
      if (openedId) void BigFile.CloseFile(openedId);
    };
  }, [target, root, selectedFormat, textFile]);

  useEffect(() => {
    if (!target || !isCsv || !ready || !fileId || loading) return;
    const key = csvConfigurationKey;
    const expectedGeneration = sourceGeneration;
    const request = requestGate.current.begin("schema");
    const requestedTarget = target;
    const requestedRoot = root;
    const ownsRequest = () =>
      requestGate.current.isCurrent(request) &&
      currentTargetRef.current === requestedTarget &&
      currentRootRef.current === requestedRoot &&
      currentCsvConfigurationRef.current === key;
    setErr("");
    setResult("");
    if (loadedSchemaKey.current === key) {
      setSchemaReady(true);
      setSchemaLoading(false);
      return;
    }
    loadedSchemaKey.current = "";
    setSchemaReady(false);
    setSchemaLoading(true);
    setColumns([]);
    setSchemaWarnings([]);
    void BigFile.CsvSchema(fileId, delim, hasHeader)
      .then((schema) => {
        if (!ownsRequest()) return;
        const normalized = normalizeBigToolsCsvSchema(schema);
        if (normalized.generation !== expectedGeneration) {
          throw new Error("CSV schema belongs to a stale source generation. Reopen the tools.");
        }
        const names = normalized.columns;
        loadedSchemaKey.current = key;
        setColumns(names);
        setSchemaWarnings(normalized.warnings);
        setSchemaReady(true);
      })
      .catch((schemaError) => {
        if (ownsRequest()) {
          setErr(errMessage(schemaError) + " Check the delimiter. Quote fields containing double quotes and double each embedded quote.");
        }
      })
      .finally(() => {
        if (ownsRequest()) setSchemaLoading(false);
      });
  }, [csvConfigurationKey, delim, fileId, hasHeader, isCsv, loading, ready, root, sourceGeneration, target]);

  useEffect(() => {
    setCanceling(false);
  }, [activeTargetJob?.id]);

  // A dropped end event must not keep the job controls locked indefinitely.
  useEffect(() => {
    if (!target || !activeJob?.id) return;
    let stopped = false;
    let timer: number;
    async function refreshJob() {
      try {
        const { sequence, active } = await BigFile.GetJobSnapshot();
        if (stopped) return;
        if (!active) useStore.getState().applyBigFileJobEvent("idle", { sequence });
        else {
          const payload = parseBigFileJobStart(active);
          if (payload?.sequence === sequence) useStore.getState().applyBigFileJobEvent("progress", payload);
        }
      } catch {
        // Retry while this job remains active. Live events can still complete it.
      }
      if (!stopped) timer = window.setTimeout(refreshJob, 5000);
    }
    timer = window.setTimeout(refreshJob, 5000);
    return () => {
      stopped = true;
      window.clearTimeout(timer);
    };
  }, [activeJob?.id, target]);

  const baseUnavailable =
    !targetStateCurrent ||
    Boolean(sourceIssue) ||
    jobBusy ||
    loading ||
    schemaLoading ||
    !ready ||
    (isCsv && (!schemaReady || loadedSchemaKey.current !== csvConfigurationKey)) ||
    (isCsv && sourceGeneration <= 0) ||
    !fileId ||
    (!isCsv && !isSql);
  const {
    independentUnavailable: unavailable,
    analysisDependentUnavailable,
  } = bigToolsSqlAvailability(baseUnavailable, analysisReady);

  if (!target) return null;

  const analyzeSql = async () => {
    if (unavailable || !isSql || analysisLoading) return;
    const request = requestGate.current.begin("analysis");
    const requestedTarget = target;
    const requestedRoot = root;
    const requestedFileId = fileId;
    const ownsRequest = () =>
      requestGate.current.isCurrent(request) &&
      currentTargetRef.current === requestedTarget &&
      currentRootRef.current === requestedRoot;
    setAnalysisLoading(true);
    setAnalysisReady(false);
    setTables([]);
    setErr("");
    setResult("");
    try {
      await checkDataToolSession(requestedFileId);
      if (!ownsRequest()) return;
      const nextTables = normalizeBigToolsSqlTables(await BigFile.SqlAnalyze(requestedFileId));
      if (!ownsRequest()) return;
      setTables(nextTables);
      setAnalysisReady(nextTables.length > 0);
      setResult(
        `Analysis complete: ${nextTables.length.toLocaleString()} table${
          nextTables.length === 1 ? "" : "s"
        } discovered.`,
      );
    } catch (analysisError) {
      if (ownsRequest()) {
        setErr(
          `SQL analysis failed: ${errMessage(
            analysisError,
          )} Find/replace, reshape, and match harvesting remain available.`,
        );
      }
    } finally {
      if (ownsRequest()) setAnalysisLoading(false);
    }
  };

  // Run a transform that returns a TransformResult (write-to-chosen-path).
  const run = async (
    label: string,
    fn: () => Promise<TransformResult>,
    requiresAnalysis = false,
  ) => {
    if (unavailable || (requiresAnalysis && analysisDependentUnavailable)) return;
    const request = requestGate.current.begin("transform");
    const requestedTarget = target;
    const requestedRoot = root;
    const requestedCsvConfiguration = currentCsvConfigurationRef.current;
    const requestedSourceGeneration = currentCsvGenerationRef.current;
    const usesCsvConfiguration = isCsv;
    const ownsRequest = () =>
      requestGate.current.isCurrent(request) &&
      currentTargetRef.current === requestedTarget &&
      currentRootRef.current === requestedRoot &&
      (!usesCsvConfiguration ||
        (currentCsvConfigurationRef.current === requestedCsvConfiguration &&
          currentCsvGenerationRef.current === requestedSourceGeneration));
    setBusy(true);
    setCanceling(false);
    setErr("");
    setResult("");
    try {
      await checkDataToolSession(fileId);
      if (!ownsRequest()) return;
      const r = await fn();
      if (!ownsRequest()) return;
      if (r.outputPath) {
        const unit = label === "Harvest" ? "matches" : isCsv ? "rows written"
          : label.startsWith("Extract") ? "statement regions" : "";
        const extra = [r.note, unit && `${Number(r.recordsWritten).toLocaleString()} ${unit}`].filter(Boolean);
        setResult(`${label} → ${r.outputPath}${extra.length ? " · " + extra.join(" · ") : ""}`);
        setStatus(`${label} → ${r.outputPath}`, "success");
        void refreshTree();
      } else {
        setResult(`${label}: cancelled`);
      }
    } catch (e) {
      if (ownsRequest()) setErr(errMessage(e));
    } finally {
      if (ownsRequest()) {
        setBusy(false);
        setCanceling(false);
      }
    }
  };

  const runInspection = async <T,>(
    channel: "profile" | "lint",
    load: () => Promise<T>,
    apply: (value: T) => void,
    requiresAnalysis = false,
  ) => {
    if (unavailable || (requiresAnalysis && analysisDependentUnavailable)) return;
    const request = requestGate.current.begin(channel);
    const requestedTarget = target;
    const requestedRoot = root;
    const requestedCsvConfiguration = currentCsvConfigurationRef.current;
    const requestedSourceGeneration = currentCsvGenerationRef.current;
    const ownsRequest = () =>
      requestGate.current.isCurrent(request) &&
      currentTargetRef.current === requestedTarget &&
      currentRootRef.current === requestedRoot &&
      (channel !== "profile" ||
        (currentCsvConfigurationRef.current === requestedCsvConfiguration &&
          currentCsvGenerationRef.current === requestedSourceGeneration));
    setBusy(true);
    setErr("");
    try {
      await checkDataToolSession(fileId);
      if (!ownsRequest()) return;
      const value = await load();
      if (ownsRequest()) apply(value);
    } catch (inspectionError) {
      if (ownsRequest()) setErr(errMessage(inspectionError));
    } finally {
      if (ownsRequest()) setBusy(false);
    }
  };

  const cancelTransform = async () => {
    if (!activeTargetJob || canceling) return;
    const request = requestGate.current.begin("cancel");
    const requestedTarget = target;
    const requestedRoot = root;
    const ownsRequest = () =>
      requestGate.current.isCurrent(request) &&
      currentTargetRef.current === requestedTarget &&
      currentRootRef.current === requestedRoot;
    const jobID = activeTargetJob.id;
    const jobTitle = activeTargetJob.title;
    setCanceling(true);
    try {
      await BigFile.CancelJob(jobID);
      if (!ownsRequest()) return;
      const currentJob = activeJobRef.current;
      if (!currentJob || currentJob.id === jobID) setResult(`Cancelling ${jobTitle}...`);
    } catch (cancelError) {
      if (!ownsRequest()) return;
      const currentJob = activeJobRef.current;
      if (!currentJob || currentJob.id === jobID) setErr(errMessage(cancelError));
      setCanceling(false);
    }
  };

  return (
    <div className="modal-overlay" onClick={requestClose}>
      <div
        ref={dialogRef}
        className="modal bigtools"
        role="dialog"
        aria-modal="true"
        aria-labelledby="bigtools-title"
        aria-busy={loading || schemaLoading || analysisLoading || jobBusy}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="bigtools__head">
          <div id="bigtools-title" className="modal__title" role="heading" aria-level={2}>
            Data tools
          </div>
          {(loading || schemaLoading || analysisLoading) && (
            <Loader2 size={15} className="spin" aria-hidden="true" />
          )}
          <button type="button" className="btn bigtools__close" aria-label="Close data tools" disabled={closeBusy} onClick={requestClose}>
            <X size={16} />
          </button>
        </div>
        <div className="bigtools__source">
          <code title={rel}>{baseName(rel)}</code>
          {!loading && targetStateCurrent && fileId && <span>{fileInfo}</span>}
        </div>

        {textFile && (
          <label className="bigtools__ctx">
            Read as
            <select value={selectedFormat ?? ""} disabled={loading || jobBusy || schemaLoading}
              onChange={(event) => {
                const kind = event.target.value;
                setFormatChoice(kind === "csv" || kind === "sql" ? { target, kind } : undefined);
              }}>
              <option value="">Detect format</option>
              <option value="csv">CSV or TSV</option>
              <option value="sql">SQL dump</option>
            </select>
          </label>
        )}
        {!loading && isCsv && (
          <div className="bigtools__ctx">
            <label>
              Delimiter
              <select value={delim} disabled={busy || schemaLoading} onChange={(e) => setDelim(e.target.value)}>
                {delimiterOptions.map((d) => (
                  <option key={d.label} value={d.val}>
                    {d.label}
                  </option>
                ))}
              </select>
            </label>
            <label className="bigtools__check">
              <input type="checkbox" checked={hasHeader} disabled={busy || schemaLoading} onChange={(e) => setHasHeader(e.target.checked)} /> Header row
            </label>
            <span className="bigtools__dim">{columns.length} columns</span>
          </div>
        )}
        {!loading && isSql && (
          <div className="bigtools__ctx bigtools__dim">
            {analysisReady
              ? `${tables.length.toLocaleString()} tables discovered`
              : "Analyze the dump to enable schema, extraction, split, lint, and fixture tools."}
          </div>
        )}
        {!loading && isCsv && csvInspect && csvInspect.candidates.length > 0 && (
          <div className="bigtools__hint" role="note">
            Ranked separator candidates:{" "}
            {csvInspect.candidates
              .map(
                (candidate) =>
                  `${candidate.name || JSON.stringify(candidate.delimiter)} (${candidate.columns} columns, score ${candidate.score.toFixed(2)})`,
              )
              .join("; ")}
          </div>
        )}
        {!loading && isCsv && csvWarnings.length > 0 && (
          <div className="bigtools__hint" role="status" aria-live="polite">
            <b>Bounded-sample warnings</b>
            <ul>
              {renderedCsvWarnings.map((warning) => (
                <li key={warning}>{warning}</li>
              ))}
            </ul>
            {omittedCsvWarnings > 0 && (
              <span>
                Showing the first {BIG_TOOLS_WARNING_DOM_LIMIT}; {omittedCsvWarnings} additional
                warnings are omitted.
              </span>
            )}
          </div>
        )}

        {sourceIssue && <div className="bigtools__err" role="alert">{sourceIssue}</div>}
        <div className="bigtools__body">
          <p className="bigtools__hint">Tools read the original file on disk. Choose a new destination for each export. Existing files are protected.</p>
          {visibleFileKind === "csv" ? (
            <CsvTools
              key={[fileId, sourceGeneration, csvConfigurationKey, schemaReady].join("/")}
              fileId={fileId} columns={columns} sourceGeneration={sourceGeneration}
              delim={delim} hasHeader={hasHeader} unavailable={unavailable} readOnly={csvReadOnly}
              run={run} runInspection={runInspection}
            />
          ) : visibleFileKind === "sql" ? (
            <SqlTools
              key={[fileId, analysisReady].join("/")}
              fileId={fileId} tables={tables} unavailable={unavailable} analysisLoading={analysisLoading}
              analysisReady={analysisReady} analysisDependentUnavailable={analysisDependentUnavailable}
              analyzeSql={analyzeSql} sqlReplaceReason={sqlReplaceReason} run={run} runInspection={runInspection}
            />
          ) : (
            <div className="bigtools__dim" role="status">
              {!targetStateCurrent || loading
                ? "Opening the file and detecting its data type…"
                : textFile ? "Select CSV or SQL to interpret this text file." : "No CSV, TSV, or SQL tools are available for this file."}
            </div>
          )}

          {(isCsv || isSql) && (
            <div className="bigtools__tool">
              <b>Harvest matches (regex → one per line)</b>
              <p className="bigtools__hint">Use a bounded pattern such as <code>{"\\d{1,12}"}</code>. Unbounded repetitions like + and * are unsupported.</p>
              <div className="bigtools__row">
                <input
                  aria-label="Regular expression to extract"
                  value={harvestPat}
                  onChange={(e) => setHarvestPat(e.target.value)}
                  placeholder="regex pattern"
                />
                <label className="bigtools__check">
                  <input type="checkbox" checked={harvestCi} onChange={(e) => setHarvestCi(e.target.checked)} /> ignore case
                </label>
                <button className="btn" aria-label="Extract regular expression matches to a new file" disabled={!ready || Boolean(sourceIssue) || jobBusy || loading || csvReadOnly || !harvestPat} onClick={() => void run("Harvest", () => BigFile.HarvestMatchesViaDialog(fileId, harvestPat, harvestCi))}>
                  Extract
                </button>
              </div>
            </div>
          )}
        </div>

        {targetStateCurrent && err && <div className="bigtools__err" role="alert">{err}</div>}
        {targetStateCurrent && result && <div className="bigtools__ok" role="status">{result}</div>}
        {jobBusy && (
          <div className="bigtools__ok" role="status" aria-live="polite">
            {activeTargetJob
              ? `${activeTargetJob.title} · ${bigFileJobProgressLabel(activeTargetJob)}${activeTargetJob.note ? ` · ${activeTargetJob.note}` : ""}`
              : activeJob
                ? "Another large-file operation is running."
                : analysisLoading
                  ? "Analyzing SQL dump…"
                  : "Starting transform…"}
          </div>
        )}

        <div className="modal__actions">
          {jobBusy && <Loader2 size={14} className="spin" aria-hidden="true" />}
          {activeTargetJob && (
            <button
              type="button"
              className="btn btn--danger"
              aria-label={`Cancel ${activeTargetJob.title}`}
              disabled={canceling}
              onClick={() => void cancelTransform()}
            >
              {canceling ? "Cancelling…" : "Cancel transform"}
            </button>
          )}
          <button type="button" ref={closeRef} className="btn btn--primary" disabled={closeBusy} onClick={requestClose}>
            Close
          </button>
        </div>
      </div>
    </div>
  );
}
