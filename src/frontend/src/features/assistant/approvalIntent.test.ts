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
