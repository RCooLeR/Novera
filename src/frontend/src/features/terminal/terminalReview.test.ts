import { expect, it } from "vitest";
import { terminalLinkURL, terminalPasteText } from "./terminalReview";

it("removes C0/C1 controls while preserving typing whitespace and always reviews their removal", () => {
  expect(terminalPasteText("a\x1b[201~\r\nb\t\x85c")).toEqual({ text: "a[201~\r\nb\tc", removedControls: true, needsReview: true });
  expect(terminalPasteText("line\nnext").needsReview).toBe(true);
  expect(terminalPasteText("plain\ttext")).toEqual({ text: "plain\ttext", removedControls: false, needsReview: false });
});
it.each(["javascript:alert(1)", "file:///private/file", "https://user:password@example.test", "invalid"])("does not navigate to %s", (uri) => {
  expect(terminalLinkURL(uri)).toBeNull();
});
it("displays the canonical URL that will actually be opened", () => {
  expect(terminalLinkURL("https://EXAMPLE.test/space here")).toBe("https://example.test/space%20here");
});
