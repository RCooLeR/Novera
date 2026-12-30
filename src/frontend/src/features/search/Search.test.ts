// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import { useStore } from "../../state/store";
import Search from "./Search";
vi.mock("../../api/services", () => ({
  Workspace: {}, Settings: {}, Git: {}, LLM: {}, Agent: {}, Db: {}, Watcher: {}, Jobs: {}, Artifacts: {}, BigFile: {}, SecretService: {}, Shell: {},
  errMessage: (error: unknown) => String(error),
}));
it("keeps content-stale search matches visible and navigable while warning about changed contents", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  const openFileAt = vi.fn(async () => {});
  useStore.setState({ ...useStore.getInitialState(), searchQuery: "needle", searchContentStale: true, openFileAt,
    searchResults: { matches: [{ path: "notes.txt", line: 2, column: 1, text: "needle found" }], fileCount: 1, truncated: false },
  }, true);
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  try {
    await act(async () => root.render(createElement(Search)));
    expect(host.textContent).toContain("may be out of date");
    const match = host.querySelector<HTMLButtonElement>(".search__match")!;
    expect(match.textContent).toContain("needle found");
    await act(async () => match.click());
    expect(openFileAt).toHaveBeenCalledExactlyOnceWith("notes.txt", 2, 1);
  } finally {
    await act(async () => root.unmount());
    host.remove();
    useStore.setState(useStore.getInitialState(), true);
    vi.unstubAllGlobals();
  }
});
