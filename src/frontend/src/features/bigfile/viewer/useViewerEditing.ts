import { useCallback, useEffect, useRef, useState } from "react";
import { BigFile, errMessage } from "../../../api/services";
import type { StagingState } from "../../../api/services";
import { SerialTaskQueue } from "../../../lib/async/serialTaskQueue";
import {
  prepareBigFileEditEntry,
  releaseBigFileEditIfClean,
} from "./bigFileEditLifecycle";
import { normalizeBigFileTextWindow, type BigFileTextWindow } from "./bigFileNavigation";
import { useStore } from "../../../state/store";
import type { useViewerPaging, ViewerNote } from "./useViewerPaging";

const editEnc = new TextEncoder();
const byteLen = (s: string) => editEnc.encode(s).length; // UTF-8 byte length (StageEdit origLen)
const EDIT_WINDOW_BYTES = 256 * 1024; // editable window budget (textarea-friendly)

interface EditOptions {
  fid: string;
  tabPath: string;
  editable: boolean;
  editMode: boolean;
  staleOnDisk: boolean;
  setEditMode: (editing: boolean) => void;
  setFollow: (following: boolean) => void;
  setNote: ViewerNote;
  cancelActiveSearch: () => void;
  paging: ReturnType<typeof useViewerPaging>;
}

export function useViewerEditing({
  fid, tabPath, editable, editMode, staleOnDisk,
  setEditMode, setFollow, setNote, cancelActiveSearch, paging,
}: EditOptions) {
  const { reset, scrollRef, scrollOpRef, viewportAnchor } = paging;
  const [editText, setEditText] = useState("");
  const [editStart, setEditStart] = useState(0);
  const [editAtEnd, setEditAtEnd] = useState(false);
  const [staging, setStaging] = useState<StagingState | null>(null);
  const [saving, setSaving] = useState(false);
  const hasStagedEdits = (staging?.editCount ?? 0) > 0;
  const setLargeFileState = useStore((state) => state.setLargeFileState);
  const reloadTab = useStore((state) => state.reloadTab);
  const refreshTree = useStore((state) => state.refreshTree);
  const closeRequested = useStore((state) => state.pendingTabClose === tabPath);

  const savedScrollRef = useRef(0);
  const stagedTextRef = useRef("");
  const [localChanges, setLocalChanges] = useState(false);
  const [stageFailed, setStageFailed] = useState(false);
  const pendingEdits = localChanges || (hasStagedEdits && !staging?.savedCopy);
  const editOrigLenRef = useRef(0); // byte length of the currently-staged window text
  const editRevisionRef = useRef("");
  const editTextRef = useRef(""); // latest textarea value (for debounced staging)
  const stagingRef = useRef<StagingState | null>(null);
  const stageTimerRef = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const stageQueueRef = useRef(new SerialTaskQueue());

  const restoreEditing = useCallback((state: StagingState | null) => {
    clearTimeout(stageTimerRef.current);
    stagingRef.current = state?.editCount ? state : null;
    editRevisionRef.current = state?.revision ?? "";
    setStaging(stagingRef.current);
    setEditStart(state?.resumeByte ?? 0);
    setEditMode(false);
    setStageFailed(false);
    setLocalChanges(false);
    editTextRef.current = "";
    stagedTextRef.current = "";
    setEditText("");
  }, [setEditMode]);

  useEffect(() => {
    if (!fid) return;
    setLargeFileState(tabPath, {
      sessionId: fid,
      revision: staging?.revision ?? "",
      dirty: pendingEdits,
    });
  }, [fid, pendingEdits, setLargeFileState, staging?.revision, tabPath]);

  const fetchEditWindow = useCallback(
    async (start: number, revision: string) => {
      if (!fid) throw new Error("Large-file edit session is unavailable.");
      const page = await BigFile.GetEditWindow(fid, start, EDIT_WINDOW_BYTES);
      if (!revision || page.revision !== revision) throw new Error("The staged edits changed. Reopen the edit window.");
      return { ...normalizeBigFileTextWindow(page, fid, EDIT_WINDOW_BYTES + 1), revision };
    },
    [fid],
  );

  const applyEditWindow = useCallback((w: BigFileTextWindow & { revision: string }) => {
    editRevisionRef.current = w.revision;
    setEditStart(w.startByte);
    setEditAtEnd(w.atEof);
    editOrigLenRef.current = w.nextByte - w.startByte;
    editTextRef.current = w.text;
    stagedTextRef.current = w.text;
    setLocalChanges(false);
    setEditText(w.text);
  }, []);

  // Stage the current textarea against the window it was loaded from. After
  // staging, the edited view of [editStart, editStart+byteLen(text)) equals the
  // text, so origLen for the next stage becomes that byte length.
  const stageNow = useCallback((): Promise<boolean> => {
    if (!fid) return Promise.resolve(false);
    const txt = editTextRef.current;
    const start = editStart;
    let outcome = false;
    return stageQueueRef.current.run(async () => {
      try {
        // Read origLen only when this mutation reaches the head of the queue.
        // A preceding stage may have changed the edited window's byte length.
        setStageFailed(false);
        if (stagedTextRef.current === txt) {
          setLocalChanges(editTextRef.current !== txt);
          return true;
        }
        const st = await BigFile.StageEdit(fid, start, editOrigLenRef.current, txt, editRevisionRef.current);
        editRevisionRef.current = st.revision;
        stagedTextRef.current = txt;
        setLocalChanges(editTextRef.current !== txt);
        editOrigLenRef.current = byteLen(txt);
        stagingRef.current = st;
        setStaging(st);
        setLargeFileState(tabPath, { revision: st.revision, dirty: (st.editCount > 0 && !st.savedCopy) || editTextRef.current !== txt });
        outcome = true;
      } catch (error) {
        setStageFailed(true);
        setNote(errMessage(error), "error");
      }
      return outcome;
    });
  }, [editStart, fid, setLargeFileState, setNote, tabPath]);

  const onEditChange = useCallback(
    (v: string) => {
      setEditText(v);
      editTextRef.current = v;
      setStageFailed(false);
      setLocalChanges(true);
      setLargeFileState(tabPath, { dirty: true });
      clearTimeout(stageTimerRef.current);
      stageTimerRef.current = setTimeout(() => void stageNow(), 700);
    },
    [setLargeFileState, stageNow, tabPath],
  );

  const enterEdit = useCallback(async (resume = false) => {
    if (!editable || !fid || saving) return;
    cancelActiveSearch();
    setFollow(false);
    setSaving(true);
    try {
      savedScrollRef.current = scrollRef.current?.scrollTop ?? 0;
      const anchor = viewportAnchor();
      await prepareBigFileEditEntry(
        () => BigFile.PrepareEditSession(fid),
        async (prepared) => {
          let target = anchor;
          if (prepared.editCount) {
            target = resume ? prepared.resumeByte : await BigFile.MapOriginalOffset(fid, anchor, prepared.revision);
          }
          return fetchEditWindow(target, prepared.revision);
        },
        (prepared, window) => {
          stagingRef.current = prepared;
          setStaging(prepared);
          applyEditWindow(window);
          setEditMode(true);
        },
        () => BigFile.ReleaseCleanEditSession(fid),
      );
    } catch (error) {
      setNote(errMessage(error), "error");
    } finally {
      setSaving(false);
    }
  }, [applyEditWindow, cancelActiveSearch, editable, fid, fetchEditWindow, saving, scrollRef, setEditMode, setFollow, setNote, viewportAnchor]);

  async function moveEditWindow(backward: boolean) {
    if (!fid || saving || staleOnDisk) return;
    clearTimeout(stageTimerRef.current);
    setSaving(true);
    try {
      if (!(await stageNow())) return;
      // The edited window may have changed length during staging. All movement
      // stays in edited byte coordinates, including after inserts and deletes.
      const end = editStart + editOrigLenRef.current;
      const target = backward ? Math.max(0, editStart - EDIT_WINDOW_BYTES / 2) : end;
      const page = await fetchEditWindow(target, editRevisionRef.current);
      if (backward ? page.startByte >= editStart : page.nextByte <= end) {
        setNote(backward ? "Start of edited file." : "End of edited file.");
        return;
      }
      applyEditWindow(page);
      setNote("");
    } catch (error) {
      setNote(errMessage(error), "error");
    } finally {
      setSaving(false);
    }
  }

  const exitEdit = useCallback(async () => {
    if (!fid) return;
    clearTimeout(stageTimerRef.current);
    setSaving(true);
    try {
      if (!(await stageNow())) return;
      const released = await releaseBigFileEditIfClean(
        stagingRef.current,
        () => BigFile.ReleaseCleanEditSession(fid),
      );
      if (released !== null) {
        stagingRef.current = released;
        setStaging(released);
      }
      scrollOpRef.current = { kind: "top", value: savedScrollRef.current };
      setEditMode(false);
    } catch (error) {
      setNote(errMessage(error), "error");
    } finally {
      setSaving(false);
    }
  }, [fid, scrollOpRef, setEditMode, setNote, stageNow]);

  const doDiscard = useCallback(async () => {
    if (!fid) return;
    clearTimeout(stageTimerRef.current);
    setSaving(true);
    try {
      await stageQueueRef.current.drain();
      const st = await BigFile.DiscardEdits(fid, editRevisionRef.current);
      editRevisionRef.current = st.revision;
      stagingRef.current = st;
      setStaging(st);
      setLargeFileState(tabPath, { dirty: false });
      setStageFailed(false);
      const anchor = editMode ? editStart : viewportAnchor();
      setLocalChanges(false);
      stagedTextRef.current = "";
      editTextRef.current = "";
      setEditMode(false);
      if (staleOnDisk) await reloadTab(tabPath);
      else await reset(fid, anchor, "top", null);
      setNote("Discarded staged edits.");
    } catch (e) {
      setNote(errMessage(e), "error");
    } finally {
      setSaving(false);
    }
  }, [fid, editMode, editStart, reset, viewportAnchor, setEditMode, setLargeFileState, setNote, tabPath, staleOnDisk, reloadTab]);

  const doSaveCopy = useCallback(async (stagedOnly = false) => {
    if (!fid || saving || staleOnDisk) return;
    clearTimeout(stageTimerRef.current);
    setSaving(true);
    try {
      if (stagedOnly) {
        // An explicit choice after a failed stage. Never replace or clear
        // the local draft with the older revision that can still be saved.
        await stageQueueRef.current.drain();
      } else if (!(await stageNow())) return;
      const result = await BigFile.SaveCopyViaDialog(fid);
      if (result.mode !== "copy") return;
      void refreshTree();
      const state = await BigFile.GetStagingState(fid);
      stagingRef.current = state;
      setStaging(state);
      setNote(stagedOnly
        ? `Saved staged edits to ${result.outputPath}. The current draft is still unsaved.`
        : `Saved edited copy to ${result.outputPath}`);
    } catch (error) {
      setNote(errMessage(error), "error");
    } finally {
      setSaving(false);
    }
  }, [fid, refreshTree, saving, setNote, stageNow, staleOnDisk]);

  useEffect(() => () => clearTimeout(stageTimerRef.current), []);
  const wasClosing = useRef(false);
  useEffect(() => {
    if (closeRequested) clearTimeout(stageTimerRef.current);
    else if (wasClosing.current && localChanges && !saving && !staleOnDisk) {
      stageTimerRef.current = setTimeout(() => void stageNow(), 700);
    }
    wasClosing.current = closeRequested;
  }, [closeRequested, localChanges, saving, stageNow, staleOnDisk]);

  // Following performs a document refresh when the file grows. A staged edit
  // owns the current document generation, so stop follow immediately and make
  // the user explicitly save or discard before live refresh can resume.
  useEffect(() => {
    if (hasStagedEdits) setFollow(false);
  }, [hasStagedEdits, setFollow]);

  return {
    staging, stagingRef, saving, hasStagedEdits, pendingEdits, restoreEditing, editText, stageFailed,
    editStart, editAtEnd, moveEditWindow,
    onEditChange, enterEdit, exitEdit, doDiscard, doSaveCopy, setLargeFileState, reloadTab,
  };
}
