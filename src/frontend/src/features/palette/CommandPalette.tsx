import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { File as FileIcon, ChevronRight } from "lucide-react";
import { useStore } from "../../state/store";
import { runMenuAction } from "../../app/menuActions";
import { useDialogFocus } from "../../hooks/useDialogFocus";

interface Command {
  id: string;
  title: string;
  run: () => void;
}

// Subsequence fuzzy match: returns a score (higher = better) or -1 if no match.
function fuzzyScore(query: string, target: string): number {
  if (!query) return 0;
  const q = query.toLowerCase();
  const t = target.toLowerCase();
  let qi = 0;
  let score = 0;
  let streak = 0;
  let prevIdx = -1;
  for (let ti = 0; ti < t.length && qi < q.length; ti++) {
    if (t[ti] === q[qi]) {
      // Only award a consecutive-run bonus for an actual run — guard against the
      // first matched char (prevIdx === -1) spuriously satisfying prevIdx === ti-1.
      streak = prevIdx >= 0 && prevIdx === ti - 1 ? streak + 1 : 0;
      score += 1 + streak * 2 + (ti === 0 || "/._- ".includes(t[ti - 1]) ? 3 : 0);
      prevIdx = ti;
      qi++;
    }
  }
  if (qi < q.length) return -1;
  return score - t.length * 0.02; // mild preference for shorter targets
}

// Cheap subsequence test used to reject non-matches before the (costlier)
// fuzzyScore pass. Both operands must already be lowercased.
function isSubsequence(q: string, t: string): boolean {
  if (!q) return true;
  let qi = 0;
  for (let ti = 0; ti < t.length && qi < q.length; ti++) {
    if (t[ti] === q[qi]) qi++;
  }
  return qi === q.length;
}

function baseName(p: string): string {
  const i = p.lastIndexOf("/");
  return i >= 0 ? p.slice(i + 1) : p;
}
function dirName(p: string): string {
  const i = p.lastIndexOf("/");
  return i > 0 ? p.slice(0, i) : "";
}

export default function CommandPalette() {
  const open = useStore((s) => s.paletteOpen);
  const mode = useStore((s) => s.paletteMode);
  const allFiles = useStore((s) => s.allFiles);
  const loadingAllFiles = useStore((s) => s.loadingAllFiles);
  const allFilesError = useStore((s) => s.allFilesError);
  const loadAllFiles = useStore((s) => s.loadAllFiles);
  const close = useStore((s) => s.closePalette);
  const canCreate = useStore((s) => s.isOpen && !s.workspaceTransitioning);

  // Commands call actions imperatively via getState() — no whole-store
  // subscription, so the palette doesn't re-render on every store mutation.
  const [query, setQuery] = useState("");
  const [sel, setSel] = useState(0);
  const selectedRef = useRef<HTMLDivElement | null>(null);
  const inputRef = useRef<HTMLInputElement | null>(null);
  const dialogRef = useDialogFocus(open, close, inputRef);

  useEffect(() => {
    if (open) {
      setQuery(mode === "commands" ? ">" : "");
      setSel(0);
    }
  }, [open, mode]);

  const isCommandMode = query.startsWith(">");
  const term = isCommandMode ? query.slice(1).trim() : query.trim();

  const commands = useMemo<Command[]>(() => {
    const get = useStore.getState;
    return [
      { id: "file.open", title: "Open Folder…", run: () => runMenuAction("open_folder") },
      { id: "file.save", title: "Save File", run: () => runMenuAction("save") },
      { id: "file.saveAll", title: "Save All", run: () => runMenuAction("save_all") },
      { id: "file.saveAs", title: "Save As…", run: () => runMenuAction("save_as") },
      { id: "file.saveCopy", title: "Save Copy…", run: () => runMenuAction("save_copy") },
      { id: "editor.format", title: "Format Document", run: () => runMenuAction("format_document") },
      ...(canCreate ? [
        { id: "file.new", title: "New File", run: () => runMenuAction("new_file") },
        { id: "folder.new", title: "New Folder", run: () => runMenuAction("new_folder") },
      ] : []),
      { id: "explorer.refresh", title: "Refresh Files", run: () => void get().refreshTree() },
      { id: "view.tasks", title: "Show: Tasks", run: () => get().setView("tasks") },
      { id: "view.explorer", title: "Show: Files", run: () => get().setView("explorer") },
      { id: "view.search", title: "Show: Search", run: () => get().setView("search") },
      { id: "view.artifacts", title: "Show: Artifacts", run: () => get().setView("artifacts") },
      { id: "view.git", title: "Show: Source Control", run: () => get().setView("git") },
      { id: "view.db", title: "Show: Database", run: () => get().setView("db") },
      { id: "view.problems", title: "Show: Problems", run: () => get().showProblems() },
      { id: "git.refresh", title: "Source Control: Refresh", run: () => {
        if (get().workspaceTrusted) void get().loadGitStatus();
        else get().requestWorkspaceTrust();
      } },
      { id: "view.settings", title: "Open Settings", run: () => get().openSettings() },
      { id: "diag.run", title: "Problems: Rescan Workspace", run: () => void get().runDiagnostics() },
      { id: "view.sidebar", title: "Toggle Sidebar", run: () => get().toggleSidebar() },
      { id: "view.panel", title: "Toggle Terminal Panel", run: () => get().togglePanel() },
      { id: "view.assistant", title: "Toggle Conversation", run: () => get().toggleAssistant() },
      { id: "layout.conversation", title: "Layout: Conversation first", run: () => get().setLayoutPreset("conversation") },
      { id: "layout.workspace", title: "Layout: Workspace first", run: () => get().setLayoutPreset("workspace") },
      { id: "layout.only", title: "Layout: Workspace only", run: () => get().showWorkspaceOnly() },
      { id: "layout.reset", title: "Layout: Reset", run: () => get().resetLayout() },
      { id: "chat.clear", title: "Assistant: Clear Conversation…", run: () => get().requestClearChat() },
    ];
  }, [canCreate]);

  const fileResults = useMemo(() => {
    if (isCommandMode || loadingAllFiles || allFilesError) return [];
    const q = term.toLowerCase();
    if (!q) return allFiles.slice(0, 50); // empty query: just show the first 50
    const scored: { f: string; score: number }[] = [];
    for (const f of allFiles) {
      // Cheap reject before the costlier scoring pass.
      if (!isSubsequence(q, f.toLowerCase())) continue;
      const score = fuzzyScore(term, f);
      if (score >= 0) scored.push({ f, score });
    }
    scored.sort((a, b) => b.score - a.score);
    return scored.slice(0, 50).map((r) => r.f);
  }, [allFiles, allFilesError, loadingAllFiles, term, isCommandMode]);

  const commandResults = useMemo(() => {
    if (!isCommandMode) return [];
    const scored = commands
      .map((c) => ({ c, score: fuzzyScore(term, c.title) }))
      .filter((r) => r.score >= 0);
    scored.sort((a, b) => b.score - a.score);
    return scored.map((r) => r.c);
  }, [commands, term, isCommandMode]);

  const count = isCommandMode ? commandResults.length : fileResults.length;

  useEffect(() => {
    if (sel >= count) setSel(count > 0 ? count - 1 : 0);
  }, [count, sel]);

  useLayoutEffect(() => {
    if (open) selectedRef.current?.scrollIntoView?.({ block: "nearest" });
  }, [open, sel, term, fileResults, commandResults]);

  if (!open) return null;

  const choose = (index: number) => {
    if (isCommandMode) {
      const cmd = commandResults[index];
      if (cmd) {
        close();
        cmd.run();
      }
    } else {
      const file = fileResults[index];
      if (file) {
        close();
        void useStore.getState().openFile(file, baseName(file));
      }
    }
  };

  return (
    <div className="palette-overlay" onMouseDown={close}>
      <div
        ref={dialogRef}
        className="palette"
        role="dialog"
        aria-modal="true"
        aria-label={isCommandMode ? "Command palette" : "Go to file"}
        onMouseDown={(e) => e.stopPropagation()}
      >
        <input
          ref={inputRef}
          className="palette__input"
          role="combobox"
          aria-label={isCommandMode ? "Search commands" : "Search workspace files"}
          aria-expanded="true"
          aria-controls="command-palette-results"
          aria-activedescendant={count > 0 ? `command-palette-option-${sel}` : undefined}
          value={query}
          spellCheck={false}
          placeholder={isCommandMode ? "Type a command…" : "Go to file…  (prefix with > for commands)"}
          onChange={(e) => {
            setQuery(e.target.value);
            setSel(0);
            if (isCommandMode && !e.target.value.startsWith(">")) void loadAllFiles();
          }}
          onKeyDown={(e) => {
            if (e.nativeEvent.isComposing) return;
            if (e.key === "ArrowDown") {
              e.preventDefault();
              setSel((i) => Math.min(i + 1, Math.max(count - 1, 0)));
            } else if (e.key === "ArrowUp") {
              e.preventDefault();
              setSel((i) => Math.max(i - 1, 0));
            } else if (e.key === "Enter") {
              e.preventDefault();
              choose(sel);
            }
          }}
        />
        <div id="command-palette-results" className="palette__list" role="listbox">
          {count === 0 &&
            (isCommandMode ? (
              <div className="palette__empty">No matching commands</div>
            ) : loadingAllFiles ? (
              <div className="palette__empty">Indexing files…</div>
            ) : allFilesError ? (
              <div className="palette__empty">
                Couldn't index files.{" "}
                <button className="btn btn--link" onMouseDown={(e) => e.preventDefault()} onClick={() => void loadAllFiles()}>
                  Retry
                </button>
              </div>
            ) : (
              <div className="palette__empty">No matches among indexed workspace files</div>
            ))}
          {isCommandMode
            ? commandResults.map((c, i) => (
                <div
                  id={`command-palette-option-${i}`}
                  ref={i === sel ? selectedRef : undefined}
                  key={c.id}
                  className={`palette__item ${i === sel ? "selected" : ""}`}
                  role="option"
                  aria-selected={i === sel}
                  onMouseEnter={() => setSel(i)}
                  onMouseDown={(e) => {
                    e.preventDefault();
                    choose(i);
                  }}
                >
                  <ChevronRight size={14} className="palette__cmdicon" />
                  <span className="palette__primary">{c.title}</span>
                </div>
              ))
            : fileResults.map((f, i) => (
                <div
                  id={`command-palette-option-${i}`}
                  ref={i === sel ? selectedRef : undefined}
                  key={f}
                  className={`palette__item ${i === sel ? "selected" : ""}`}
                  role="option"
                  aria-selected={i === sel}
                  onMouseEnter={() => setSel(i)}
                  onMouseDown={(e) => {
                    e.preventDefault();
                    choose(i);
                  }}
                  title={f}
                >
                  <FileIcon size={14} className="palette__cmdicon" />
                  <span className="palette__primary">{baseName(f)}</span>
                  <span className="palette__secondary">{dirName(f)}</span>
                </div>
              ))}
        </div>
        {!isCommandMode && (
          <div className="palette__empty" role="status">
            {!loadingAllFiles && allFiles.length >= 8000 ? "Index limited to the first 8,000 files. " : ""}
            Common dependency, output, and cache folders are available in Files.{" "}
            {!loadingAllFiles && !allFilesError &&
              <button className="btn btn--link" onClick={() => void loadAllFiles()}>Refresh index</button>}
          </div>
        )}
      </div>
    </div>
  );
}
