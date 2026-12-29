import { expect, it } from "vitest";
import { decodeTerminalOutput } from "./terminalOutput";

it("decodes terminal bytes and rejects invalid or oversized batches", () => {
  expect(decodeTerminalOutput("4oI=")).toEqual(new Uint8Array([0xe2, 0x82]));
  expect(() => decodeTerminalOutput("!")).toThrow();
  expect(() => decodeTerminalOutput("")).toThrow("Invalid terminal output size.");
  expect(() => decodeTerminalOutput(btoa("x".repeat(64 * 1024 + 1)))).toThrow("Invalid terminal output size.");
});
