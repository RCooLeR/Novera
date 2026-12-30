import { useCallback, useEffect, useRef, useState } from "react";
import { BigFile, errMessage } from "../../../api/services";
import { LatestRequest } from "../../../lib/async/latestRequest";
import { BigFileSearchRequestOwner } from "./bigFileSearchRequest";
import {
  bigFileLineTarget,
  exactSearchLocation,
  normalizeBigFileMatchWindow,
  parseBigFileLocation,
} from "./bigFileNavigation";
import { textRows, WINDOW_BYTES, type Mode, type useViewerPaging, type ViewerNote } from "./useViewerPaging";
import { ROW_HEIGHT } from "./viewportRows";

const MATCH_BYTES = 1 << 20;

export function useViewerSearch() {
  const searchRequestOwnerRef = useRef(
    new BigFileSearchRequestOwner((requestId) => {
      void BigFile.CancelSearch(requestId).catch(() => undefined);
    }),
  );
  const cancelActiveSearch = useCallback(() => {
    const active = !!searchRequestOwnerRef.current.activeRequestId;
    searchRequestOwnerRef.current.cancel();
    return active;
  }, []);
  return { searchRequestOwnerRef, cancelActiveSearch };
}

export function useViewerNavigation(
  fid: string, size: number, mode: Mode,
  { applyPage, setHighlightOff, reset, viewRequestsRef, viewportAnchor }: ReturnType<typeof useViewerPaging>,
  { searchRequestOwnerRef, cancelActiveSearch }: ReturnType<typeof useViewerSearch>,
  setFollow: (follow: boolean) => void,
  setNote: ViewerNote,
  indexChoice: "deferred" | "failed" | null,
  setIndexChoice: (value: "failed") => void,
) {
  const [query, setQuery] = useState("");
  const [regex, setRegex] = useState(false);
  const [caseSensitive, setCaseSensitive] = useState(false);
  const [gotoVal, setGotoVal] = useState("");
  const lastHitRef = useRef<{ start: number; end: number } | null>(null); // last match, for direction-aware stepping
  const resumeRef = useRef<{ offset: number; backward: boolean; wrapped: boolean; canWrap: boolean } | null>(null);
  const findContextRequestsRef = useRef(new LatestRequest());
  const gotoContextRequestsRef = useRef(new LatestRequest());

  useEffect(() => {
    const find = findContextRequestsRef.current;
    const goTo = gotoContextRequestsRef.current;
    return () => {
      find.invalidate();
      goTo.invalidate();
    };
  }, [fid]);

  const clearFindContext = useCallback(() => {
    cancelActiveSearch();
    findContextRequestsRef.current.invalidate();
    lastHitRef.current = null;
    resumeRef.current = null;
    setHighlightOff(null);
    setNote("");
  }, [cancelActiveSearch, setHighlightOff, setNote]);

  // ---- search ----
  const runFind = useCallback(
    async (backward: boolean) => {
      if (!fid || !query) return;
      cancelActiveSearch();
      const generation = viewRequestsRef.current.begin();
      const contextGeneration = findContextRequestsRef.current.begin();
      const isCurrent = () =>
        viewRequestsRef.current.isCurrent(generation) &&
        findContextRequestsRef.current.isCurrent(contextGeneration);
      let searchSettled = false;
      let requestId = "";
      setFollow(false);
      setNote("Searching…");
      try {
        const seek = async (offset: number) => {
          requestId = await BigFile.BeginSearchRequest(fid);
          if (!isCurrent()) {
            void BigFile.CancelSearch(requestId).catch(() => undefined);
            requestId = "";
            return null;
          }
          searchRequestOwnerRef.current.activate(requestId);
          const hit = backward
            ? await BigFile.FindPrevRequest(requestId, query, offset, regex, caseSensitive, false)
            : await BigFile.FindNextRequest(requestId, query, offset, regex, caseSensitive, false);
          searchRequestOwnerRef.current.settle(requestId);
          requestId = "";
          return isCurrent() ? hit : null;
        };
        const last = lastHitRef.current;
        const resume = resumeRef.current?.backward === backward ? resumeRef.current : null;
        const from = resume?.offset ?? (last ? (backward ? last.start : last.end) : viewportAnchor());
        const boundary = backward ? size : 0;
        let wrapped = resume?.wrapped ?? (backward ? from === 0 : from >= size);
        const canWrap = resume?.canWrap ?? (!wrapped && from !== boundary);
        let hit = await seek(wrapped && !resume ? boundary : from);
        if (!hit) return;
        if (!hit.found && !hit.unsupported && !hit.timedOut && !wrapped && canWrap) {
          wrapped = true;
          hit = await seek(boundary);
          if (!hit) return;
        }
        if (hit.unsupported) {
          setNote(hit.message || "Search not supported for this file.");
          searchSettled = true;
          return;
        }
        if (hit.timedOut) {
          if (Number.isSafeInteger(hit.offset) && hit.offset > 0 && hit.offset < size) {
            resumeRef.current = { offset: hit.offset, backward, wrapped, canWrap };
            setNote(`Search paused near byte ${hit.offset.toLocaleString()}. Choose Find ${backward ? "previous" : "next"} again to continue.`);
          } else {
            setNote("Search timed out before completing another chunk. Try a shorter pattern or jump to a different position.");
          }
          searchSettled = true;
          return;
        }
        resumeRef.current = null;
        if (!hit.found) {
          setNote("No matches.");
          searchSettled = true;
          return;
        }
        const exact = exactSearchLocation(hit.offset, hit.length, hit.line);
        if (!exact.ok) {
          setNote(exact.message);
          searchSettled = true;
          return;
        }
        const { offset: off, length, line } = exact.location;
        lastHitRef.current = { start: off, end: off + Math.max(1, length) };
        const prefix = wrapped ? "Wrapped · " : "";
        const estimate = hit.message ? "≈ " : "";
        setNote(`${prefix}Byte ${off.toLocaleString()}${line > 0 ? " · " + estimate + "line " + line.toLocaleString() : ""}`);
        searchSettled = true;
        if (mode === "hex") await reset(fid, off - (off % 16), "top", off);
        else {
          const match = normalizeBigFileMatchWindow(
            await BigFile.GetMatchWindow(fid, off, length, Math.min(MATCH_BYTES, Math.max(WINDOW_BYTES, length + 512))),
            fid,
          );
          if (!isCurrent()) return;
          if (!match.found) {
            await reset(fid, off, "top", off);
          } else {
            const matchedRows = textRows(match.window);
            let textStart = 0;
            for (const row of matchedRows) {
              const textEnd = textStart + row.text.length;
              if (match.from >= textStart && match.to <= textEnd) {
                row.matchFrom = match.from - textStart;
                row.matchTo = match.to - textStart;
                break;
              }
              textStart = textEnd + 1;
            }
            const rowIndex = matchedRows.findIndex((row) => row.matchFrom !== undefined);
            if (rowIndex >= 0) {
              const row = matchedRows[rowIndex];
              const location = row.gutter ? `${row.approximate ? "≈ " : ""}Line ${row.gutter} · ` : "";
              setNote(`${prefix}${location}Byte ${off.toLocaleString()}`);
            }
            const scrollTop = Math.max(0, rowIndex - 2) * ROW_HEIGHT;
            applyPage({ ...match.window, rows: matchedRows }, "top", off, scrollTop);
          }
        }
      } catch (e) {
        if (isCurrent()) {
          setNote(errMessage(e), "error");
          searchSettled = true;
        }
      } finally {
        if (requestId) searchRequestOwnerRef.current.settle(requestId);
        // Scrolling, reloading, or switching view can supersede the lookup
        // without starting another search. Do not leave its transient status
        // visible forever, but never clear a newer query's status.
        if (!searchSettled && findContextRequestsRef.current.isCurrent(contextGeneration)) {
          setNote((current) => (current === "Searching…" ? "" : current));
        }
      }
    },
    [applyPage, cancelActiveSearch, fid, query, regex, caseSensitive, mode, reset, searchRequestOwnerRef,
      setFollow, setNote, size, viewRequestsRef, viewportAnchor],
  );

  // ---- go to line / 0xOFFSET / percent ----
  const runGoto = useCallback(async () => {
    if (!fid) return;
    cancelActiveSearch();
    const location = parseBigFileLocation(gotoVal, size);
    if (location.kind === "error") {
      setNote(location.message);
      return;
    }
    const generation = viewRequestsRef.current.begin();
    const contextGeneration = gotoContextRequestsRef.current.begin();
    const isCurrent = () =>
      viewRequestsRef.current.isCurrent(generation) &&
      gotoContextRequestsRef.current.isCurrent(contextGeneration);
    setFollow(false);
    try {
      let byte: number;
      let gotoMessage = "";
      if (location.kind === "byte") {
        byte = location.offset;
      } else {
        const resolution = await BigFile.ResolveLine(fid, location.line);
        if (!isCurrent()) return;
        if (!resolution.exact && resolution.indexFailed) {
          setIndexChoice("failed");
          setNote("The line index stopped before this line was available.");
          return;
        }
        if (!resolution.exact && !resolution.indexComplete && indexChoice === "deferred") {
          setNote("Build the line index to jump to a line, or use a byte offset or percentage.");
          return;
        }
        const target = bigFileLineTarget(resolution, location.line);
        if (target.kind === "unavailable") {
          setNote(target.message);
          return;
        }
        byte = target.offset;
        gotoMessage = target.message;
      }
      if (!isCurrent()) return;
      if (byte > size) {
        setNote("The requested offset is past the end of this file.");
        return;
      }
      lastHitRef.current = null;
      resumeRef.current = null;
      setNote(gotoMessage);
      await reset(fid, Math.max(0, byte), "top", null);
    } catch (e) {
      if (isCurrent()) setNote(errMessage(e), "error");
    }
  }, [cancelActiveSearch, fid, gotoVal, indexChoice, size, reset, setFollow, setIndexChoice, setNote, viewRequestsRef]);

  const changeGoto = (value: string) => {
    gotoContextRequestsRef.current.invalidate();
    setGotoVal(value);
    setNote("");
  };

  return {
    query, setQuery, regex, setRegex, caseSensitive, setCaseSensitive, clearFindContext, runFind,
    gotoVal, changeGoto, runGoto,
  };
}
