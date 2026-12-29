import { describe, expect, it } from "vitest";
import { sqlReplacementIssue, sqlReplaceUnavailableReason } from "./sqlReplaceCapability";

describe("sqlReplaceUnavailableReason", () => {
  it("allows deletion but blocks ambiguous replacement escapes and whitespace-only searches", () => {
    expect(sqlReplacementIssue("old", "")).toBe("");
    expect(sqlReplacementIssue("  ", "")).toMatch(/non-space/);
    expect(sqlReplacementIssue("old", "new\\path")).toMatch(/backslashes/);
  });
  it("allows non-binary UTF-8 SQL", () => {
    expect(sqlReplaceUnavailableReason({ binary: false, encoding: "UTF-8", detected: "SQL" })).toBe("");
  });

  it("explains binary, encoding, and file-type rejection", () => {
    expect(sqlReplaceUnavailableReason({ binary: true, encoding: "UTF-8", detected: "binary" })).toMatch(/binary input/);
    expect(sqlReplaceUnavailableReason({ binary: false, encoding: "UTF-16LE", detected: "SQL" })).toMatch(/requires UTF-8/);
    expect(sqlReplaceUnavailableReason({ binary: false, encoding: "UTF-8", detected: "text" })).toMatch(/requires a SQL dump/);
  });

  it("normalizes backend casing", () => {
    expect(sqlReplaceUnavailableReason({ binary: false, encoding: "utf-8", detected: "sql" })).toBe("");
  });
});
