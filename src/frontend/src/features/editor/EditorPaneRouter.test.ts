// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import type { Monaco } from "@monaco-editor/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ResolvedTheme } from "../../lib/theme";
import { useStore, type Tab } from "../../state/store";
import EditorPaneRouter from "./EditorPaneRouter";

const ui = vi.hoisted(() => ({ theme: "dark" as ResolvedTheme }));
vi.mock("../../hooks/useResolvedTheme", () => ({ useResolvedTheme: () => ui.theme }));
vi.mock("../../api/services", () => ({
  Workspace: {}, Settings: {}, Git: {}, LLM: {}, Agent: {}, Db: {},
  Watcher: { Watch: vi.fn() }, Jobs: {}, Artifacts: {}, BigFile: {}, SecretService: {}, Shell: {},
  errMessage: (error: unknown) => String(error),
}));
vi.mock("../bigfile/viewer/BigFileView", () => ({ default: () => null }));
vi.mock("../table", () => ({ TableView: () => null }));

// Exercise the real React wrapper with a small model cache, so reusing a URI
// behaves the same way as it does with Monaco's browser editor.
const models = new Map<string, Model>();
interface Model {
  uri: { path: string };
  text: string;
  language: string;
  getEOL: () => string;
  getLineCount: () => number;
  pushEOL: (sequence: number) => void;
  getFullModelRange: () => object;
  dispose: () => void;
}

let activeEditor: ReturnType<typeof createEditor> | undefined;
function createEditor(container: HTMLElement, { model, readOnly }: { model: Model; readOnly?: boolean }) {
  let onChange: (() => void) | undefined;
  const input = document.createElement("textarea");
  input.ariaLabel = "Monaco test editor";
  input.readOnly = Boolean(readOnly);
  input.value = model.text;
  const edit = (text: string) => {
    model.text = text.replace(/\r\n|\r|\n/g, model.getEOL());
    input.value = text;
    onChange?.();
  };
  input.addEventListener("input", () => edit(input.value));
  container.append(input);
  const editor = {
    getModel: () => model,
    setModel: (next: Model) => {
      model = next;
      input.value = model.text;
    },
    getValue: vi.fn(() => model.text),
    getOption: () => input.readOnly,
    setValue: edit,
    saveViewState: () => ({ position: input.selectionStart }),
    restoreViewState: (view?: { position: number }) => {
      if (view) input.setSelectionRange(view.position, view.position);
    },
    addAction: vi.fn(() => ({ dispose: vi.fn() })),
    updateOptions: vi.fn((options: { readOnly?: boolean }) => { input.readOnly = Boolean(options.readOnly); }),
    pushUndoStop: vi.fn(),
    executeEdits: (_source: string, edits: { text: string }[]) => edit(edits[0].text),
    onDidChangeModelContent: (listener: () => void) => {
      onChange = listener;
      return { dispose: () => { onChange = undefined; } };
    },
    dispose: () => { if (activeEditor === editor) activeEditor = undefined; },
  };
  activeEditor = editor;
  return editor;
}

type DiffModel = { original: Model; modified: Model };
const createDiffEditor = vi.fn(() => {
  let model: DiffModel | null = null;
  return {
    getModel: () => model,
    setModel: (next: DiffModel) => { model = next; },
    updateOptions: vi.fn(),
    dispose: vi.fn(),
  };
});

const monaco = {
  Uri: { parse: (path: string) => ({ path }) },
  KeyMod: { CtrlCmd: 1 },
  KeyCode: { KeyS: 2 },
  editor: {
    EditorOption: { readOnly: 1 },
    EndOfLineSequence: { LF: 0, CRLF: 1 },
    create: createEditor,
    createDiffEditor,
    createModel: (text: string, language: string, uri: Model["uri"] = { path: `inmemory://model/${models.size}` }): Model => {
      let eol = text.includes("\r\n") ? "\r\n" : "\n";
      const model = {
        uri, text: text.replace(/\r\n|\r|\n/g, eol), language,
        getEOL: () => eol,
        getLineCount: () => model.text.split("\n").length,
        pushEOL: (sequence: number) => {
          eol = sequence ? "\r\n" : "\n";
          model.text = model.text.replace(/\r\n|\r|\n/g, eol);
        },
        getFullModelRange: () => ({}),
        dispose: vi.fn(() => models.delete(uri.path)),
      };
      models.set(uri.path, model);
      return model;
    },
    getModel: (uri: Model["uri"]) => models.get(uri.path),
    setModelLanguage: (model: Model, language: string) => { model.language = language; },
    setTheme: vi.fn(),
    onDidChangeMarkers: () => ({ dispose: vi.fn() }),
  },
};

vi.mock("./monaco", async () => {
  const { loader } = await import("@monaco-editor/react");
  loader.config({ monaco: monaco as unknown as Monaco });
  return { monaco };
});

describe("editor line endings", () => {
  it("keeps mixed line endings on disk and makes conversion an explicit draft edit", async () => {
    const original = "a\r\nb\nc\r";
    const tab = file(1, "script.txt", original);
    await updateTabs(1, [tab], tab);
    expect(input().readOnly).toBe(true);
    expect(useStore.getState().tabs[0].content).toBe(original);

    const useLF = Array.from(host.querySelectorAll("button")).find((button) => button.textContent === "Use LF");
    await act(async () => useLF?.click());
    expect(input().readOnly).toBe(false);
    expect(activeEditor!.getModel().getEOL()).toBe("\n");
    expect(useStore.getState().tabs[0]).toMatchObject({ content: "a\nb\nc\n", savedContent: original });
  });

  it("uses the externally reloaded line ending for the next edit", async () => {
    const tab = file(1, "script.ts", "a\nb\n");
    await updateTabs(1, [tab], tab);
    const reloaded = { ...tab, content: "a\r\nb\r\n", savedContent: "a\r\nb\r\n", sourceVersion: 1, revision: "2" };
    await updateTabs(1, [reloaded], reloaded);
    expect(activeEditor!.getModel().getEOL()).toBe("\r\n");

    await act(async () => {
      input().value += "edited\n";
      input().dispatchEvent(new Event("input", { bubbles: true }));
    });
    expect(useStore.getState().tabs[0].content).toBe("a\r\nb\r\nedited\r\n");
  });
});

let host: HTMLDivElement;
let root: Root;
const input = () => host.querySelector<HTMLTextAreaElement>("[aria-label='Monaco test editor']")!;

function file(instanceId: number, path: string, content: string, language = "markdown"): Tab {
  return { instanceId, path, name: path, kind: "file", language, content, savedContent: content, revision: "1", binary: false, tooLarge: false };
}

async function updateTabs(workspaceInstanceId: number, tabs: Tab[], active: Tab) {
  await act(async () => useStore.setState({ workspaceInstanceId, tabs, activePath: active.path }));
  await act(async () => vi.dynamicImportSettled());
}

beforeEach(async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ui.theme = "dark";
  createDiffEditor.mockClear();
  monaco.editor.setTheme.mockClear();
  useStore.setState(useStore.getInitialState(), true);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  await act(async () => root.render(createElement(EditorPaneRouter)));
});

afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  models.clear();
  vi.unstubAllGlobals();
});

describe("live Monaco theme", () => {
  it("changes the text editor palette in place while keeping the draft and selection", async () => {
    ui.theme = "light";
    const tab = file(1, "README.md", "Saved text");
    await updateTabs(1, [tab], tab);
    expect(monaco.editor.setTheme).toHaveBeenLastCalledWith("novera-light");
    const editor = activeEditor;
    const model = editor!.getModel();
    editor!.getValue.mockClear();

    await act(async () => {
      input().value = "Unsaved draft";
      input().dispatchEvent(new Event("input", { bubbles: true }));
      input().setSelectionRange(2, 5);
    });
    ui.theme = "dark";
    await act(async () => root.render(createElement(EditorPaneRouter)));

    expect(monaco.editor.setTheme).toHaveBeenLastCalledWith("novera-dark");
    expect(activeEditor).toBe(editor);
    expect(activeEditor!.getModel()).toBe(model);
    expect(editor!.getValue).toHaveBeenCalledOnce();
    expect(model.dispose).not.toHaveBeenCalled();
    expect(useStore.getState().tabs[0].content).toBe("Unsaved draft");
    expect([input().selectionStart, input().selectionEnd]).toEqual([2, 5]);
  });

  it("switches the live diff theme without recreating the diff or its models", async () => {
    const tab: Tab = { ...file(1, "diff:README.md", ""), kind: "diff", diffOld: "Original", diffNew: "Changed" };
    await updateTabs(1, [tab], tab);
    expect(monaco.editor.setTheme).toHaveBeenLastCalledWith("novera-dark");
    const diff = createDiffEditor.mock.results[0].value;
    const model = diff.getModel()!;

    ui.theme = "light";
    await act(async () => root.render(createElement(EditorPaneRouter)));

    expect(monaco.editor.setTheme).toHaveBeenLastCalledWith("novera-light");
    expect(createDiffEditor).toHaveBeenCalledOnce();
    expect(diff.dispose).not.toHaveBeenCalled();
    expect(diff.getModel()).toBe(model);
    expect(model.original.text).toBe("Original");
    expect(model.modified.text).toBe("Changed");
  });
});

describe("Monaco tab models", () => {
  it("opens Files from the empty editor without creating a model", async () => {
    const openFiles = host.querySelector<HTMLButtonElement>("[aria-label='Open Files']")!;
    expect(openFiles.textContent).toBe("Files");
    await act(async () => openFiles.click());
    expect(useStore.getState().view).toBe("explorer");
    expect(activeEditor).toBeUndefined();
  });

  it("opens the second workspace's file even when the relative path is the same", async () => {
    const first = file(1, "docs/README.md", "Project A");
    const other = file(2, "other.txt", "Another file", "plaintext");
    await updateTabs(1, [first, other], first);
    const firstModel = activeEditor!.getModel();
    await updateTabs(1, [first, other], other);
    const otherModel = activeEditor!.getModel();
    const foreignModel = monaco.editor.createModel("unrelated", "plaintext", { path: "inmemory://unrelated" });

    const second = file(1, first.path, "Project B");
    await updateTabs(2, [second], second);
    expect(input().value).toBe("Project B");
    expect(activeEditor!.getModel()).not.toBe(firstModel);
    expect(activeEditor!.getModel().language).toBe("markdown");
    expect(activeEditor!.getModel().uri.path).toMatch(/\/docs\/README\.md$/);
    expect(firstModel.dispose).toHaveBeenCalledOnce();
    expect(otherModel.dispose).toHaveBeenCalledOnce();
    expect(foreignModel.dispose).not.toHaveBeenCalled();

    await act(async () => {
      input().value += " updated";
      input().dispatchEvent(new Event("input", { bubbles: true }));
    });
    expect(useStore.getState().tabs[0].content).toBe("Project B updated");
  });

  it("keeps edits and view state on an open tab and disposes a closed inactive model", async () => {
    const first = file(1, "README.md", "Original");
    const other = file(2, "other.txt", "Other", "plaintext");
    await updateTabs(1, [first, other], first);
    const firstModel = activeEditor!.getModel();
    await act(async () => {
      input().value = "Unsaved draft";
      input().dispatchEvent(new Event("input", { bubbles: true }));
      input().setSelectionRange(3, 3);
    });

    await act(async () => useStore.getState().setActive(other.path));
    const otherModel = activeEditor!.getModel();
    await act(async () => useStore.getState().setActive(first.path));
    expect(activeEditor!.getModel()).toBe(firstModel);
    expect(input().value).toBe("Unsaved draft");
    expect(input().selectionStart).toBe(3);

    await act(async () => {
      useStore.getState().setActive(other.path);
      useStore.getState().closeTab(first.path);
    });
    expect(firstModel.dispose).toHaveBeenCalledOnce();
    expect(otherModel.dispose).not.toHaveBeenCalled();

    const reopened = file(3, first.path, "Fresh from disk");
    await updateTabs(1, [other, reopened], reopened);
    expect(input().value).toBe("Fresh from disk");
    expect(activeEditor!.getModel()).not.toBe(firstModel);
  });

  it("applies file reloads made while the Monaco editor is unmounted", async () => {
    const first = file(1, "README.md", "Original");
    const table = { ...file(2, "data.csv", ""), kind: "table" as const, rel: "data.csv" };
    await updateTabs(1, [first, table], first);
    const model = activeEditor!.getModel();
    const refreshed = { ...first, content: "Reloaded", savedContent: "Reloaded", revision: "2" };
    await updateTabs(1, [refreshed, table], table);
    expect(activeEditor).toBeUndefined();
    await act(async () => useStore.getState().setActive(first.path));
    expect(activeEditor!.getModel()).toBe(model);
    expect(input().value).toBe("Reloaded");
    expect(useStore.getState().tabs[0].content).toBe("Reloaded");
  });

  it("carries dirty content and the new language into a renamed file", async () => {
    const original = file(1, "draft.txt", "Saved", "plaintext");
    await updateTabs(1, [original], original);
    const model = activeEditor!.getModel();
    const renamed = { ...original, name: "draft.md", path: "draft.md", language: "markdown", content: "Unsaved" };

    await updateTabs(1, [renamed], renamed);
    expect(input().value).toBe("Unsaved");
    expect(activeEditor!.getModel().language).toBe("markdown");
    expect(useStore.getState().tabs[0].savedContent).toBe("Saved");
    expect(model.dispose).toHaveBeenCalledOnce();
  });
});

it("replaces the undo baseline for clean external refreshes while retaining the visible caret", async () => {
  const tab = file(1, "growing.log", "original text", "plaintext");
  await updateTabs(1, [tab], tab);
  input().setSelectionRange(3, 3);
  const reset = vi.spyOn(activeEditor!, "setValue");
  const execute = vi.spyOn(activeEditor!, "executeEdits");
  const refreshed = { ...tab, content: "replacement text", savedContent: "replacement text", revision: "2", sourceVersion: 1 };
  await updateTabs(1, [refreshed], refreshed);
  expect(reset).toHaveBeenCalledWith("replacement text");
  expect(execute).not.toHaveBeenCalled();
  expect(input().selectionStart).toBe(3);
});

it("shows a missing-file recovery action without losing the only editor copy", async () => {
  const recreateMissingTab = vi.fn(async () => ({ ok: true as const, outcome: "saved" as const, submittedContent: "preserved" }));
  useStore.setState({ recreateMissingTab });
  const missing = { ...file(1, "notes.txt", "preserved"), missingOnDisk: true, staleOnDisk: true };
  await updateTabs(1, [missing], missing);
  expect(host.textContent).toContain("unsaved until it is recreated");
  const recreate = Array.from(host.querySelectorAll("button")).find((button) => button.textContent === "Recreate file")!;
  await act(async () => recreate.click());
  expect(recreateMissingTab).toHaveBeenCalledExactlyOnceWith("notes.txt");
  expect(input().value).toBe("preserved");
});

it("releases the save action on each editor remount", async () => {
  const first = file(900, "first.txt", "first");
  const second = file(901, "second.txt", "second");
  await updateTabs(1, [first, second], first);
  const action = activeEditor!.addAction;
  const disposable = action.mock.results[0].value;
  expect(action).toHaveBeenCalledOnce();
  await updateTabs(1, [first, second], second);
  expect(disposable.dispose).toHaveBeenCalledOnce();
  const next = activeEditor!.addAction.mock.results[0].value;
  await updateTabs(1, [], second);
  expect(next.dispose).toHaveBeenCalledOnce();
});
