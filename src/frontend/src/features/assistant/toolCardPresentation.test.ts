import { describe, expect, it } from "vitest";
import { toolCardPresentation } from "./toolCardPresentation";

describe("toolCardPresentation", () => {
  it.each([
    ["write_file", '{"path":"report.txt","content":1}', "content"],
    ["http_request", '{"url":"https://example.test","body":{}}', "body"],
    ["apply_edit", '{"path":"file.txt","oldText":[],"newText":"safe"}', "oldText"],
  ])("safely rejects non-string display arguments for %s", (tool, raw, field) => {
    const presentation = toolCardPresentation(tool, raw);

    expect(presentation.argumentError).toContain(field);
    expect(presentation.approvalSafe).toBe(false);
    expect(presentation.detail).toBeNull();
  });

  it.each(["not-json", "[]", "null", '"arguments"'])('safely rejects a non-object payload: %s', (raw) => {
    expect(() => toolCardPresentation("write_file", raw)).not.toThrow();
    expect(toolCardPresentation("write_file", raw).approvalSafe).toBe(false);
  });

  it("keeps valid numeric fields that are not rendered while measuring only strings", () => {
    const presentation = toolCardPresentation("db_query", '{"sql":"SELECT 1","limit":100}');

    expect(presentation).toMatchObject({
      summary: "SELECT 1",
      detail: "SELECT 1",
      argumentError: null,
      approvalSafe: true,
    });
  });
});

it("selects the actual action target in the presence of unrelated arguments", () => {
  const raw = JSON.stringify({ url: "decoy", command: "test", path: "real", from: "old", to: "new", connectionId: "main" });
  expect(toolCardPresentation("write_file", raw).summary).toBe("real");
  expect(toolCardPresentation("move_file", raw).summary).toBe("old → new");
  expect(toolCardPresentation("run_command", raw).summary).toBe("test");
  expect(toolCardPresentation("db_query", raw).summary).toBe("main");
});

it("explains database discovery approvals", () => {
  expect(toolCardPresentation("db_list_connections", "{}").prompt).toContain("saved database connections");
  expect(toolCardPresentation("db_list_tables", '{"connectionId":"db"}').prompt).toContain("table names");
});
