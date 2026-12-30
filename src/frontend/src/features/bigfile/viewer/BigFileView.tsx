import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import ViewerToolbar from "./ViewerToolbar";
import StagedEditRecovery from "./StagedEditRecovery";
import StagedComparison from "./StagedComparison";
import { BigFile, errMessage } from "../../../api/services";
import type { BigFileMeta } from "../../../api/services";
import { highlighterFor } from "./lineHighlight";
import ViewerRows from "./ViewerRows";
import { normalizeBigFileState } from "./bigFileNavigation";
import { useViewerEditing } from "./useViewerEditing";
import EditProgress from "./EditProgress";
import LargeFileSaveActions from "./LargeFileSaveActions";
import { useViewerPaging, loadHex, loadText, loadTail, type Mode, type ViewerNote } from "./useViewerPaging";
import { useViewerNavigation, useViewerSearch } from "./useViewerNavigation";

const needsHex = (meta: BigFileMeta) => meta.binary || meta.encodingRequiresConfirmation;
const changedSource = /opened source changed|source (?:file )?(?:has )?changed|source identity or content changed|file changed during/i;

// The reader displays the original bytes. The separate edit window stages
// changes in the Go session until the user saves a copy or discards them.
export default function BigFileView({
  active = true,
  abs,
  name,
  tabPath,
  binaryHint,
  sourceVersion = 0,
  staleOnDisk = false,
}: {
  active?: boolean;
  abs: string;
  name: string;
  tabPath: string;
  binaryHint?: boolean;
  sourceVersion?: number;
  staleOnDisk?: boolean;
}) {
  const [fileId, setFileId] = useState("");
  const [openingId, setOpeningId] = useState("");
  const [size, setSize] = useState(0);
  const [metadata, setMetadata] = useState<BigFileMeta | null>(null);
  const [changingEncoding, setChangingEncoding] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const refreshRef = useRef<symbol | null>(null);
  const binary = metadata?.binary ?? !!binaryHint;
  const editable = !!metadata?.editable;
  const [mode, setMode] = useState<Mode>(binaryHint ? "hex" : "text");
  const [error, setError] = useState("");
  const [openAttempt, setOpenAttempt] = useState(0);
  const [follow, setFollow] = useState(false);
  const [note, setMessage] = useState("");
  const [staleGeneration, setStaleGeneration] = useState<number | null>(null);
  const sourceChanged = staleOnDisk || staleGeneration === metadata?.generation;
  const [indexChoice, setIndexChoice] = useState<"deferred" | "failed" | null>(null);
  const [indexing, setIndexing] = useState(false);
  const generationRef = useRef(0);
  const setNote = useCallback<ViewerNote>((message, kind) => {
    // Successful output paths and search text can contain the same words.
    if (kind === "error" && typeof message === "string" && changedSource.test(message)) {
      setStaleGeneration(generationRef.current);
    }
    setMessage(message);
  }, []);

  // Editing (UTF-8/LF files only). One window is editable at a time; staged
  // edits accumulate in the engine session and are applied on save.
  const [editMode, setEditMode] = useState(false);
  const modeRef = useRef<Mode>(mode); // current mode, read inside the follow-tail closure
  modeRef.current = mode;
  const detected = metadata?.detected ?? "";
  const tokenizer = useMemo(() => binary ? null : highlighterFor(detected, name), [binary, detected, name]);
  const sourceVersionRef = useRef(sourceVersion);
  const fid = fileId;
  const search = useViewerSearch();
  const { cancelActiveSearch } = search;
  const paging = useViewerPaging(fid, size, mode, editMode, active, cancelActiveSearch, setNote,
    !indexChoice && !follow && !refreshing && !sourceChanged);
  const {
    rows, setRows, atBof, atEof, approx, scrollRef, highlightOff,
    beginPage, finishPage, applyPage, viewRequestsRef, viewportAnchor, reset, prependPrev, appendNext, onScroll,
  } = paging;
  const navigation = useViewerNavigation(fid, size, mode, paging, search, setFollow, setNote, indexChoice, setIndexChoice);
  const { clearFindContext } = navigation;
  const {
    staging, stagingRef, saving, hasStagedEdits, pendingEdits, restoreEditing, editText, stageFailed,
    editStart, editAtEnd, moveEditWindow,
    onEditChange, enterEdit, exitEdit, doDiscard, doSaveCopy, setLargeFileState, reloadTab,
  } = useViewerEditing({
    fid, tabPath, editable, editMode, staleOnDisk: sourceChanged,
    setEditMode, setFollow, setNote, cancelActiveSearch, paging,
  });

  const applyMetadata = useCallback((meta: BigFileMeta) => {
    if (!Number.isSafeInteger(meta.size) || meta.size < 0) {
      throw new Error("The file size exceeds the exact byte navigation range.");
    }
    setSize(meta.size);
    generationRef.current = meta.generation;
    setIndexChoice(meta.indexDeferred ? "deferred" : null);
    setStaleGeneration(null);
    setMetadata(meta);
    if (needsHex(meta)) setMode("hex");
    return meta.size;
  }, []);

  async function changeEncoding(encoding: string) {
    if (!fid || saving || editMode || staleOnDisk || hasStagedEdits || indexing || changingEncoding || follow) return;
    const anchor = viewportAnchor();
    clearFindContext();
    setChangingEncoding(true);
    const request = beginPage();
    try {
      const next = await BigFile.SetViewerEncoding(fid, generationRef.current, encoding);
      if (!viewRequestsRef.current.isCurrent(request)) return;
      const total = applyMetadata(next);
      restoreEditing(null);
      setRows([]);
      const view = needsHex(next) ? "hex" : "text";
      setMode(view);
      await reset(fid, Math.min(anchor, total), "top", null, total, view);
    } catch (cause) {
      if (viewRequestsRef.current.isCurrent(request)) setNote(errMessage(cause), "error");
    } finally {
      finishPage(request);
      setChangingEncoding(false);
    }
  }

  async function buildIndex() {
    if (!fid || indexing || !indexChoice) return;
    const generation = generationRef.current;
    setIndexing(true);
    setFollow(false);
    try {
      await BigFile.BuildLineIndex(fid, generation);
      if (generation === generationRef.current) {
        setIndexChoice(null);
        setNote("Line index ready. Enter a line number to jump to it.");
      }
    } catch (cause) {
      if (generation === generationRef.current) setNote(errMessage(cause), "error");
    } finally {
      setIndexing(false);
    }
  }

  // A refresh changes the host document even if a later view request wins.
  // Own the paging barrier until the buffer belongs to the new metadata.
  const refreshDocument = useCallback(async (anchor: number | null, view: Mode) => {
    if (refreshRef.current) return;
    const owner = Symbol();
    refreshRef.current = owner;
    setRefreshing(true);
    const request = beginPage();
    clearFindContext();
    try {
      const refreshed = await BigFile.RefreshFile(fid);
      if (refreshRef.current !== owner) return;
      const total = applyMetadata(refreshed);
      restoreEditing(null);
      clearFindContext();
      setRows([]);
      setNote(anchor === null ? "" : "Reloaded after an external file change.");
      const nextView = needsHex(refreshed) ? "hex" : view;
      if (anchor === null) {
        const generation = beginPage();
        try {
          const tail = await loadTail(fid, total, nextView);
          if (viewRequestsRef.current.isCurrent(generation)) applyPage(tail, "bottom");
        } finally {
          finishPage(generation);
        }
      } else {
        if (await reset(fid, Math.min(anchor, total), "top", null, total, nextView)) setError("");
      }
    } finally {
      finishPage(request);
      if (refreshRef.current === owner) {
        refreshRef.current = null;
        setRefreshing(false);
      }
    }
  }, [applyMetadata, applyPage, beginPage, clearFindContext, fid, finishPage, reset, restoreEditing, setNote, setRows, viewRequestsRef]);

  const reloadSource = useCallback(() => {
    if (!fid || saving || staleOnDisk || pendingEdits || follow) return;
    // An unmodified editor has no scroll element. Its window starts at an
    // original byte unless a retained edit has shifted the offsets.
    const anchor = editMode && !hasStagedEdits ? editStart : viewportAnchor();
    // A refresh invalidates the backend edit session. Close a clean editor
    // before the async request starts so new text cannot be lost in flight.
    if (editMode) setEditMode(false);
    void refreshDocument(anchor, mode).catch((error) => setNote(errMessage(error), "error"));
  }, [editMode, editStart, fid, follow, hasStagedEdits, mode, pendingEdits, refreshDocument, saving, setNote, staleOnDisk, viewportAnchor]);

  useEffect(() => {
    // Coalesce background changes until the tab has a layout box again.
    if (!active || sourceVersionRef.current === sourceVersion || !fid || saving || changingEncoding || refreshing) return;
    sourceVersionRef.current = sourceVersion;
    reloadSource();
  }, [active, changingEncoding, fid, refreshing, reloadSource, saving, sourceVersion]);

  // Search and navigation update the note. Keep recovery available until
  // the stale generation itself is replaced, even without a watcher event.
  useEffect(() => {
    if (sourceChanged) setFollow(false);
  }, [sourceChanged]);

  // ---- open / close the file in the engine ----
  useEffect(() => {
    let alive = true;
    let openedId = "";
    setRefreshing(false);
    const requests = viewRequestsRef.current;
    const generation = beginPage();
    setError("");
    setFileId("");
    setOpeningId("");
    setRows([]);
    BigFile.OpenFile(abs)
      .then(async (m) => {
        if (!alive || !viewRequestsRef.current.isCurrent(generation)) {
          void BigFile.CloseFile(m.fileId);
          return;
        }
        openedId = m.fileId;
        setOpeningId(m.fileId);
        const recovered = await BigFile.GetStagingState(m.fileId);
        if (!alive || !requests.isCurrent(generation)) return;
        restoreEditing(recovered);
        setOpeningId("");
        setFileId(m.fileId);
        applyMetadata(m);
        const initialMode: Mode = needsHex(m) ? "hex" : "text";
        setMode(initialMode);
        const first = initialMode === "hex" ? loadHex(m.fileId, 0) : loadText(m.fileId, 0);
        return first.then((r) => {
          if (!alive || !viewRequestsRef.current.isCurrent(generation)) return;
          applyPage(r, "top");
        });
      })
      .catch((e) => {
        if (!alive || !requests.isCurrent(generation)) return;
        // A stale source can prevent a preview while staged state remains.
        // Keep the settlement actions visible even when the read fails.
        if (stagingRef.current?.editCount || (openedId && changedSource.test(errMessage(e)))) setNote(errMessage(e), "error");
        else setError(errMessage(e));
      })
      .finally(() => {
        if (alive) finishPage(generation);
      });
    return () => {
      alive = false;
      refreshRef.current = null;
      cancelActiveSearch();
      requests.invalidate();
      setLargeFileState(tabPath, { sessionId: "" });
      // The host releases the last owner atomically with retaining dirty edits.
      if (openedId) void BigFile.CloseFile(openedId);
    };
  }, [abs, applyMetadata, applyPage, beginPage, cancelActiveSearch, finishPage, restoreEditing,
    openAttempt, setLargeFileState, setNote, setRows, stagingRef, tabPath, viewRequestsRef]);

  const switchMode = useCallback(
    async (m: Mode) => {
      if (m === mode || !fid) return;
      cancelActiveSearch();
      const anchor = viewportAnchor();
      const generation = beginPage();
      setFollow(false);
      setMode(m);
      try {
        const r = m === "hex" ? await loadHex(fid, anchor - (anchor % 16)) : await loadText(fid, anchor);
        if (!viewRequestsRef.current.isCurrent(generation)) return;
        applyPage(r, "top");
      } catch (error) {
        if (viewRequestsRef.current.isCurrent(generation)) {
          setMode(mode);
          setNote(errMessage(error), "error");
        }
      } finally {
        finishPage(generation);
      }
    },
    [applyPage, beginPage, cancelActiveSearch, finishPage, mode, fid, setNote, viewRequestsRef, viewportAnchor],
  );

  // ---- follow-tail ----
  const refreshTail = useRef(refreshDocument);
  useEffect(() => { refreshTail.current = refreshDocument; }, [refreshDocument]);
  useEffect(() => {
    if (!active || !follow || !fid || hasStagedEdits) return;
    let cancelled = false;
    let polling = false;
    let retries = 0;
    clearFindContext();

    // Text tailing is one backend operation that walks backward from EOF under
    // a strict byte/line budget. Hex mode is already byte-exact, so one final
    // fixed-size hex window is sufficient as well.
    const jumpTail = async (total: number, generation: number, view: Mode) => {
      const r = await loadTail(fid, total, view);
      if (cancelled || !viewRequestsRef.current.isCurrent(generation)) return;
      applyPage(r, "bottom");
    };

    const poll = async (initial: boolean) => {
      if (polling || cancelled || refreshRef.current) return;
      polling = true;
      try {
        const state = normalizeBigFileState(await BigFile.FileState(fid));
        if (cancelled) return;
        const changed = !state.sameOpenedFile || state.changedFromOpen;
        if (!initial && !changed && !retries) return;
        if (changed) {
          await refreshTail.current(null, modeRef.current);
        } else {
          const generation = beginPage();
          try {
            await jumpTail(state.size, generation, modeRef.current);
          } finally {
            finishPage(generation);
          }
        }
        retries = 0;
      } catch (error) {
        if (!cancelled) {
          if (changedSource.test(errMessage(error)) && ++retries < 4) return;
          setFollow(false);
          setNote(`Follow stopped. ${errMessage(error)}`, "error");
        }
      } finally {
        polling = false;
      }
    };

    void poll(true);
    const t = setInterval(() => {
      void poll(false);
    }, 1200);
    return () => {
      cancelled = true;
      clearInterval(t);
    };
  }, [active, applyPage, beginPage, clearFindContext, finishPage, follow, fid, hasStagedEdits, setNote, viewRequestsRef]);

  if (error) return (
    <div className="editor-placeholder" role="alert">
      {error}
      <button type="button" className="btn" disabled={refreshing} onClick={() => setOpenAttempt((n) => n + 1)}>Retry</button>
    </div>
  );

  return (
    <div className="bfv">
      <ViewerToolbar
        name={name} metadata={metadata} binaryHint={binaryHint} size={size} mode={mode} approx={approx}
        byteOffsets={rows[0]?.gutter === ""}
        navigation={navigation} follow={follow} setFollow={setFollow} editMode={editMode}
        hasStagedEdits={hasStagedEdits} saving={saving || indexing || sourceChanged || refreshing} changingEncoding={changingEncoding || refreshing}
        changeEncoding={changeEncoding} switchMode={switchMode} enterEdit={enterEdit} exitEdit={exitEdit}
      />
      {metadata?.encodingRequiresConfirmation && (
        <div className="bfv__note" role="status">Showing bytes. Choose an encoding to read and search this file as text.</div>
      )}
      <EditProgress fileId={openingId || fid} />
      {indexChoice && !binary && !editMode && (
        <div className="bfv__editbanner">
          <span>{indexChoice === "failed" ? "Line indexing stopped." : "Automatic indexing is off for this storage location."} Building the index reads the entire file.</span>
          <button type="button" className="btn" disabled={indexing || saving || sourceChanged || pendingEdits || changingEncoding || refreshing}
            onClick={() => void buildIndex()}>
            {indexChoice === "failed" ? "Retry indexing" : "Build line index"}
          </button>
        </div>
      )}
      {sourceChanged && !staleOnDisk ? (
        <div className="bfv__editbanner" role="alert">
          <span>The file changed on disk.{pendingEdits && " Copy any draft text you need before discarding edits."}</span>
          <button type="button" className="btn" disabled={saving || pendingEdits || follow || changingEncoding || refreshing}
            onClick={reloadSource}>Reload from disk</button>
        </div>
      ) : note && <div className="bfv__note" role="status" aria-live="polite">{note}</div>}

      {staleOnDisk && (
        <div className="bfv__editbanner" role="alert">
          <span>The source changed. A copy cannot be verified against this version. Copy text you need before discarding edits.</span>
          <span className="bfv__spacer" />
          <button
            type="button"
            className="btn"
            disabled={saving || pendingEdits}
            title={pendingEdits ? "Discard pending edits before reloading" : "Reload the latest disk version"}
            onClick={() => void reloadTab(tabPath)}
          >
            Reload from disk
          </button>
        </div>
      )}

      {!editMode && staging && staging.editCount > 0 && (
        <div className="bfv__editbanner">
          <span>
            Showing original · {staging.editCount} {staging.savedCopy ? "saved" : "unsaved"} edit{staging.editCount === 1 ? "" : "s"}
            {staging.netDelta !== 0
              ? ` · ${staging.netDelta > 0 ? "+" : ""}${Number(staging.netDelta).toLocaleString()} bytes`
              : ""}
          </span>
          <span className="bfv__spacer" />
          {sourceChanged ? <StagedEditRecovery key={fid} fileId={fid} /> : (
            <button type="button" className="btn" disabled={saving} onClick={() => void enterEdit(true)}>
              Resume
            </button>
          )}
          <LargeFileSaveActions
            saving={saving}
            hasEdits
            stale={sourceChanged}
            discardDanger
            onSaveCopy={() => void doSaveCopy()}
            onDiscard={() => void doDiscard()}
          />
        </div>
      )}

      {!editMode && staging && staging.editCount > 0 && !sourceChanged && (
        <StagedComparison fileId={fid} start={staging.resumeByte} />
      )}

      {editMode ? (
        <div className="bfv__editwrap">
          {stageFailed && (
            <div className="bfv__editbanner" role="alert">
              <span>The latest text could not be staged. Copy it from this window before discarding.</span>
              {hasStagedEdits && !staging?.savedCopy && !sourceChanged && (
                <button type="button" className="btn" disabled={saving} onClick={() => void doSaveCopy(true)}>
                  Save staged edits only…
                </button>
              )}
            </div>
          )}
          <div className="bfv__edittoolbar">
            <span>
              Editing · {staging?.editCount ?? 0} edit{(staging?.editCount ?? 0) === 1 ? "" : "s"}
              {staging?.savedCopy && !pendingEdits && " · Saved as copy"}
              {staging && staging.netDelta !== 0
                ? ` · ${staging.netDelta > 0 ? "+" : ""}${Number(staging.netDelta).toLocaleString()} B`
                : ""}
            </span>
            <span className="bfv__spacer" />
            <button type="button" className="btn" disabled={saving || sourceChanged || editStart === 0}
              onClick={() => void moveEditWindow(true)}>Earlier</button>
            <span>Byte {editStart.toLocaleString()}</span>
            <button type="button" className="btn" disabled={saving || sourceChanged || editAtEnd}
              onClick={() => void moveEditWindow(false)}>Later</button>
            {hasStagedEdits && (stageFailed || sourceChanged) && <StagedEditRecovery key={fid} fileId={fid} />}
            <LargeFileSaveActions
              saving={saving}
              hasEdits={pendingEdits}
              stale={sourceChanged}
              onSaveCopy={() => void doSaveCopy()}
              onDiscard={() => void doDiscard()}
            />
            <button type="button" className="btn btn--primary" disabled={saving || (sourceChanged && pendingEdits)} onClick={() => void exitEdit()}>
              Done
            </button>
          </div>
          <textarea
            className="bfv__edit"
            key={editStart}
            aria-label={`Edit window for ${name}`}
            value={editText}
            disabled={saving}
            spellCheck={false}
            wrap="off"
            onChange={(e) => onEditChange(e.target.value)}
          />
        </div>
      ) : (
        <ViewerRows name={name} rows={rows} nextByte={paging.nextByte} atBof={atBof} atEof={atEof}
          highlightOff={highlightOff} scrollRef={scrollRef} tokenize={mode === "text" ? tokenizer : null}
          onScroll={onScroll} earlier={prependPrev} later={appendNext} />
      )}
    </div>
  );
}
