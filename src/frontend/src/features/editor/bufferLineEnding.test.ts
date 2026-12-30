import { expect, it, vi } from "vitest";
import type { Tab } from "../../state/storeTypes";
import { bufferLineEnding, rememberBufferLineEnding } from "./bufferLineEnding";
import { lineEnding } from "../../lib/workspace/lineEndings";
vi.mock("../../lib/workspace/lineEndings", () => ({ lineEnding: vi.fn(() => "Mixed EOL") }));
it("uses the model hint without scanning and rescans a replacement snapshot only once", () => {
  const tab = { content: "large text" } as Tab;
  rememberBufferLineEnding(tab, "CRLF");
  expect(bufferLineEnding(tab)).toBe("CRLF");
  expect(lineEnding).not.toHaveBeenCalled();
  const reloaded = { ...tab, content: "external mixed text" };
  expect(bufferLineEnding(reloaded)).toBe("Mixed EOL");
  expect(bufferLineEnding(reloaded)).toBe("Mixed EOL");
  expect(lineEnding).toHaveBeenCalledOnce();
});
