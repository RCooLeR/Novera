import { useEffect, useRef, useState } from "react";
import { Terminal as XTerm } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import { WebLinksAddon } from "@xterm/addon-web-links";
import "@xterm/xterm/css/xterm.css";
import { errMessage, Shell, Term } from "../../api/services";
import { writeClipboardText } from "../../lib/ui/clipboard";
import { useStore } from "../../state/store";
import { useResolvedTheme } from "../../hooks/useResolvedTheme";
import { attachTerminalRenderer } from "./terminalAttachment";
import { decodeTerminalOutput } from "./terminalOutput";
import { terminalThemes } from "./terminalThemes";

// Serialize terminal Start/Close calls across React effect generations. This
// ensures a workspace change cannot start the replacement PTY before the old
// effect's pending Start has either been adopted or closed.
let terminalLifecycle: Promise<void> = Promise.resolve();

function enqueueTerminalLifecycle<T>(operation: () => Promise<T>): Promise<T> {
  const result = terminalLifecycle.then(operation, operation);
  terminalLifecycle = result.then(
    () => undefined,
    () => undefined,
  );
  return result;
}

function openTerminalLink(_event: MouseEvent, uri: string) {
  let url: URL;
  try {
    url = new URL(uri);
  } catch {
    return;
  }
  if (!["http:", "https:"].includes(url.protocol) || url.username || url.password) return;
  void Shell.OpenExternal(uri).catch((error: unknown) => {
    useStore.getState().setStatus(errMessage(error), "error");
  });
}

export default function TerminalView() {
  const ref = useRef<HTMLDivElement | null>(null);
  const terminalRef = useRef<XTerm | null>(null);
  const restartRef = useRef<(() => void) | null>(null);
  const ensureStartedRef = useRef<(() => void) | null>(null);
  const confirmPasteRef = useRef<(() => void) | null>(null);
  const cancelPasteButton = useRef<HTMLButtonElement>(null);
  const [restart, setRestart] = useState<{ root: string; message: string } | null>(null);
  const [pasteReviewSession, setPasteReviewSession] = useState("");
  const theme = terminalThemes[useResolvedTheme()];
  const themeRef = useRef(theme);
  const isOpen = useStore((state) => state.isOpen);
  const workspaceRoot = useStore((state) => state.root);
  const workspaceTransitioning = useStore((state) => state.workspaceTransitioning);
  const terminalSessionId = useStore((state) => state.terminalSessionId);

  useEffect(() => {
    if (pasteReviewSession === terminalSessionId) cancelPasteButton.current?.focus();
  }, [pasteReviewSession, terminalSessionId]);

  // Update in place so toggling the theme keeps the PTY and scrollback alive.
  useEffect(() => {
    themeRef.current = theme;
    if (terminalRef.current) terminalRef.current.options.theme = theme;
  }, [theme]);

  useEffect(() => {
    if (!isOpen) return;
    const el = ref.current;
    if (!el) return;

    const term = new XTerm({
      fontFamily: "Cascadia Code, JetBrains Mono, Consolas, monospace",
      fontSize: 13,
      cursorBlink: !window.matchMedia?.("(prefers-reduced-motion: reduce)").matches,
      theme: themeRef.current,
      linkHandler: { activate: openTerminalLink },
    });
    terminalRef.current = term;
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.loadAddon(new WebLinksAddon(openTerminalLink));
    term.open(el);

    let id = "";
    let closed = true; // gated until a session id is assigned (or after exit)
    let starting = false;
    let started = false; // first fit+start is deferred until the element has size
    let disposed = false;
    let writeBuffer = "";
    let flushScheduled = false;
    let writingSession = "";
    let read: ReturnType<typeof Term.Read> | undefined;
    let releaseWrite: (() => void) | undefined;

    const reportError = (operation: string, error: unknown) => {
      if (!disposed) term.writeln(`\r\n\x1b[31m[terminal ${operation} failed: ${String(error)}]\x1b[0m`);
    };

    const clearPasteReview = () => {
      confirmPasteRef.current = null;
      setPasteReviewSession("");
    };
    const paste = (text: string, session = id) => {
      if (disposed || closed || id !== session || !text) return;
      if (/[\r\n]/.test(text) && !term.modes.bracketedPasteMode) {
        confirmPasteRef.current = () => {
          clearPasteReview();
          if (closed || id !== session || disposed) return;
          term.paste(text);
          term.focus();
        };
        setPasteReviewSession(session);
      } else {
        term.paste(text);
      }
    };
    term.attachCustomKeyEventHandler((event) => {
      if (event.type !== "keydown" || !event.ctrlKey || event.altKey) return true;
      if (event.code === "Backquote" && !document.querySelector('[aria-modal="true"]')) {
        event.preventDefault();
        useStore.getState().togglePanel();
        return false;
      }
      if (event.code === "KeyC" && (event.shiftKey || term.hasSelection())) {
        event.preventDefault();
        if (term.hasSelection()) {
          void writeClipboardText(term.getSelection()).catch((error: unknown) => reportError("copy", error));
        }
        return false;
      }
      if (event.code === "KeyV" && event.shiftKey) {
        event.preventDefault();
        const session = id;
        if (navigator.clipboard?.readText) {
          void navigator.clipboard.readText().then((text) => paste(text, session))
            .catch((error: unknown) => reportError("paste", error));
        } else {
          reportError("paste", "Clipboard access is unavailable.");
        }
        return false;
      }
      return true;
    });
    const onPaste = (event: ClipboardEvent) => {
      if (!event.clipboardData) return;
      event.preventDefault();
      event.stopPropagation();
      paste(event.clipboardData.getData("text/plain"));
    };
    el.addEventListener("paste", onPaste, true);

    const handleExit = (session: string, message: string) => {
      closed = true;
      clearPasteReview();
      if (useStore.getState().terminalSessionId === session) useStore.setState({ terminalSessionId: null });
      writeBuffer = "";
      setRestart({ root: workspaceRoot, message });
    };

    const pullOutput = async (session: string) => {
      try {
        while (!disposed && !closed && id === session) {
          const pending = Term.Read(session);
          read = pending;
          const output = await pending;
          if (read === pending) read = undefined;
          if (disposed || closed || id !== session) return;
          if (output.exited) {
            if (output.truncated) term.writeln("\r\n[output was cut short while closing the shell]");
            const reason = output.signaled ? "terminated" : output.code < 0 ? "closed" : `exited with code ${output.code}`;
            term.writeln(`\r\n[process ${reason} — press Enter to restart]`);
            handleExit(session, "Shell exited.");
            return;
          }
          // xterm queues writes internally. Wait for parsing to finish before
          // requesting more, including when the terminal panel is hidden.
          const bytes = decodeTerminalOutput(output.data);
          await new Promise<void>((resolve) => {
            releaseWrite = resolve;
            term.write(bytes, () => {
              if (releaseWrite === resolve) releaseWrite = undefined;
              resolve();
            });
          });
        }
      } catch (error) {
        read = undefined;
        if (disposed || closed || id !== session) return;
        reportError("output", error);
        handleExit(session, "Terminal output was interrupted.");
        void enqueueTerminalLifecycle(() => Term.Close(session)).catch((error: unknown) => reportError("close", error));
      }
    };

    // Send a single batch at a time for each session. Bridge calls may complete
    // out of order, and queued bytes belong only to the shell that received them.
    const flushWrites = async () => {
      flushScheduled = false;
      if (!writeBuffer || disposed || closed || !id || writingSession === id) return;
      const session = id;
      const data = writeBuffer;
      writeBuffer = "";
      writingSession = session;
      try {
        await Term.Write(session, data);
      } catch (error) {
        if (id === session && !closed) reportError("write", error);
      } finally {
        if (writingSession === session) writingSession = "";
        if (id === session && writeBuffer) void flushWrites();
      }
    };

    const start = async () => {
      const canStart = () => {
        const state = useStore.getState();
        return !disposed && state.isOpen && state.root === workspaceRoot && !state.workspaceTransitioning && el.clientWidth > 0 && el.clientHeight > 0;
      };
      if (starting || !canStart()) return;
      starting = true;
      setRestart(null);
      id = ""; // drop the stale id so a late write can't hit a dead session
      writeBuffer = "";
      try {
        await enqueueTerminalLifecycle(async () => {
          await attachTerminalRenderer();
          if (!canStart()) {
            started = false;
            return;
          }
          const newId = await Term.Start(term.cols, term.rows);
          if (!canStart()) {
            started = false;
            await Term.Close(newId);
            return;
          }
          id = newId;
          useStore.setState({ terminalSessionId: newId });
          closed = false;
          void pullOutput(newId);
        });
      } catch (err) {
        if (disposed) console.error("terminal lifecycle failed after disposal", err);
        else {
          term.writeln("Failed to start terminal: " + String(err));
          setRestart({ root: workspaceRoot, message: "The shell could not start." });
        }
      } finally {
        starting = false;
      }
    };
    restartRef.current = () => {
      void start();
      term.focus();
    };

    // Defer the first fit()+start() until the element actually has a size — the
    // panel can mount the terminal hidden (zero-sized), which would otherwise
    // start the PTY with bogus geometry.
    const ensureStarted = () => {
      if (started || useStore.getState().workspaceTransitioning || el.clientWidth === 0 || el.clientHeight === 0) return;
      started = true;
      fit.fit();
      void start();
    };
    ensureStartedRef.current = ensureStarted;

    term.onData((d) => {
      if (closed) {
        if (d === "\r") void start(); // restart after the shell exited
        return;
      }
      if (!id) return;
      if (writeBuffer.length + d.length > 128 * 1024) {
        reportError("write", "Input is too large or the shell is still receiving earlier input.");
        return;
      }
      writeBuffer += d;
      if (!flushScheduled) {
        flushScheduled = true;
        queueMicrotask(() => void flushWrites());
      }
    });

    ensureStarted();

    const onResize = () => {
      // A preserved terminal can be inside a hidden tab, panel or dock.
      if (el.clientWidth === 0 || el.clientHeight === 0) return;
      if (!started) {
        ensureStarted();
        return;
      }
      fit.fit();
      if (id && !closed) void Term.Resize(id, term.cols, term.rows).catch((error) => reportError("resize", error));
    };
    const ro = new ResizeObserver(onResize);
    ro.observe(el);

    return () => {
      disposed = true;
      if (useStore.getState().terminalSessionId === id) useStore.setState({ terminalSessionId: null });
      restartRef.current = null;
      ensureStartedRef.current = null;
      terminalRef.current = null;
      confirmPasteRef.current = null;
      el.removeEventListener("paste", onPaste, true);
      ro.disconnect();
      void read?.cancel().catch((error: unknown) => console.error("terminal output cancellation failed", error));
      releaseWrite?.();
      releaseWrite = undefined;
      void enqueueTerminalLifecycle(async () => {
        if (id) await Term.Close(id);
      }).catch((error) => console.error("terminal close failed", error));
      term.dispose();
    };
  }, [isOpen, workspaceRoot]);

  useEffect(() => {
    if (!workspaceTransitioning) ensureStartedRef.current?.();
  }, [workspaceTransitioning]);

  if (!isOpen) {
    return <div className="panel__empty" role="status">Open a folder to start a terminal.</div>;
  }
  return (
    <div className="terminal-view" key={workspaceRoot}>
      {restart?.root === workspaceRoot && <div className="terminal-view__notice" role="status">
        {restart.message}
        <button type="button" className="btn" disabled={workspaceTransitioning} onClick={() => restartRef.current?.()}>Restart terminal</button>
      </div>}
      {pasteReviewSession && pasteReviewSession === terminalSessionId && (
        <div className="terminal-view__notice" role="group" aria-label="Review multiline paste">
          The shell may execute each pasted line immediately.
          <button ref={cancelPasteButton} type="button" className="btn" onClick={() => {
            confirmPasteRef.current = null;
            setPasteReviewSession("");
            terminalRef.current?.focus();
          }}>Cancel</button>
          <button type="button" className="btn" onClick={() => confirmPasteRef.current?.()}>Paste lines</button>
        </div>
      )}
      <div className="term" ref={ref} />
    </div>
  );
}
