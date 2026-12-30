// @vitest-environment jsdom
import { expect, it, vi } from "vitest";
import { formatText } from "./formatText";

const model = vi.hoisted(() => ({ detectIndentation: vi.fn(), updateOptions: vi.fn(), setEOL: vi.fn(),
  getValue: vi.fn(() => "formatted"), dispose: vi.fn() }));
const action = vi.hoisted(() => ({ isSupported: () => true, run: vi.fn(async () => {}) }));
vi.mock("./monaco", () => ({ monaco: { editor: {
  createModel: () => model, EndOfLineSequence: { LF: 0, CRLF: 1 },
  create: () => ({ getAction: () => action, dispose: vi.fn() }),
} } }));

it.each(["\t", "  "])("preserves detected indentation (%s) for background formatting", async (indentation) => {
  model.detectIndentation.mockClear();
  await expect(formatText(`{\n${indentation}"nested": 1\n}`, "json", 4, "LF")).resolves.toBe("formatted");
  expect(model.detectIndentation).toHaveBeenCalledExactlyOnceWith(true, 4);
  expect(model.updateOptions).not.toHaveBeenCalled();
});
