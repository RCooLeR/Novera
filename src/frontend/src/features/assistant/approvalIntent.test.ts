import { describe, expect, it } from "vitest";
import { approvalIntentPages, approvalReview, formatApprovalIntent, visibleApprovalText } from "./approvalIntent";

describe("approval intent rendering", () => {
  it("makes every character reachable without clipping a dangerous tail", () => {
    const raw = JSON.stringify({ tool: "write_file", args: { content: `prefix-${"x".repeat(50)}-dangerous-tail` } });
    const formatted = formatApprovalIntent(raw);
    const pages = approvalIntentPages(raw, 17);

    expect(pages.length).toBeGreaterThan(1);
    expect(pages.join("")).toBe(formatted);
    expect(pages.join("")).toContain("dangerous-tail");
  });

  it("preserves malformed input verbatim so a protocol error is visible", () => {
    const raw = "not-json\nwith-tail";
    expect(approvalIntentPages(raw, 4).join("")).toBe(raw);
  });
});

describe("verified action details", () => {
  const expiresAt = "2033-01-01T10:00:00Z";
  const identity = { runId: "run", callId: "action", tool: "apply_edit", expiresAt };
  const card = {
    ...identity, id: "message", role: "tool" as const, content: "", intentDigest: "a".repeat(64),
    args: JSON.stringify({ path: "decoy" }),
    intent: JSON.stringify({
      version: 1, ...identity, workspaceRoot: "root", workspaceGeneration: 3,
      resources: [{ path: "real.txt", state: "file" }],
      args: { path: "real.txt", oldText: "first\nsecond", newText: "after" },
    }),
  };

  it("reads files and edit details only from the bound request", () => {
    expect(approvalReview(card)?.fields.map((field) => field.value)).toEqual(["root", "real.txt", "first\nsecond", "after"]);
    expect(approvalReview({ ...card, runId: "other" })).toBeNull();
    expect(approvalReview({ ...card, callId: "next" })).toBeNull();
    expect(approvalReview({ ...card, tool: "run_command" })).toBeNull();
    expect(approvalReview({ ...card, intentDigest: "bad" })).toBeNull();
  });

  it("exposes invisible controls and never cuts surrogate pairs across pages", () => {
    expect(visibleApprovalText("a\u202eb\u200bc")).toBe("a⟦U+202E⟧b⟦U+200B⟧c");
    expect(approvalIntentPages("a🚀x", 2)).toEqual(["a🚀", "x"]);
  });
});

it("marks default-ignorable characters, Hangul fillers, braille blank and nonstandard spaces", () => {
  const points = [0xFE01, 0xE0101, 0x3164, 0x115F, 0x1160, 0xFFA0, 0x034F, 0x180B, 0x2800, 0x00A0, 0x3000];
  for (const point of points) {
    expect(visibleApprovalText(`a${String.fromCodePoint(point)}b`)).toBe(`a⟦U+${point.toString(16).toUpperCase().padStart(4, "0")}⟧b`);
  }
  expect(visibleApprovalText("ordinary space\n\ttab")).toBe("ordinary space\n\ttab");
});

it("shows the bound database identity and effective row limit while ignoring args.limit", () => {
  const expiresAt = "2033-01-01T10:00:00Z";
  const identity = { runId: "run", callId: "db", tool: "db_query", expiresAt };
  const envelope = { version: 1, ...identity, workspaceRoot: "root", args: { connectionId: "id", sql: "SELECT 1", limit: 5 },
    database: { name: "Test data", kind: "sqlite", rowLimit: 200 } };
  const msg = { ...identity, id: "message", role: "tool" as const, content: "", intentDigest: "a".repeat(64), intent: JSON.stringify(envelope) };
  expect(approvalReview(msg)?.fields).toEqual(expect.arrayContaining([
    { label: "Database", value: "Test data" }, { label: "Database type", value: "sqlite" },
    { label: "Connection", value: "id" }, { label: "SQL", value: "SELECT 1" }, { label: "Row limit", value: "200" },
  ]));
  expect(approvalReview(msg)?.fields).not.toContainEqual({ label: "Row limit", value: "5" });
  expect(approvalReview({ ...msg, intent: JSON.stringify({ ...envelope, database: { name: "Test", kind: "sqlite", rowLimit: "5" } }) })).toBeNull();
});
