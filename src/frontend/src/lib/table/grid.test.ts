import { describe, expect, it } from "vitest";
import { toCsv, sortIndices } from "./grid";
import { isTabular, languageForPath } from "../workspace/lang";

describe("grid", () => {
  it("neutralizes CSV formula injection (GRID-1)", () => {
    const { text: csv, notice } = toCsv(["a"], [["=1+1"], ["safe"]]);
    expect(notice).toContain("apostrophe to 1 cell ");
    expect(csv).toContain("'=1+1");
    expect(csv).toContain("safe");
  });

  it("preserves signed numeric values, timestamps and long cells while guarding formulas", () => {
    const value = "z".repeat(8000);
    const rows = [["-9007199254740993", "-1.75", "2025-03-18T10:12:01.123456789Z", value], ["-1+2", "  =cmd", "@fn", "+2+3"]];
    const { text: csv, notice } = toCsv(["a", "b", "c", "d"], rows);
    expect(notice).toContain("apostrophe to 4 cells ");
    expect(csv.split("\n")[1]).toBe(rows[0].join(","));
    expect(csv.split("\n")[2]).toBe("'-1+2,'  =cmd,'@fn,'+2+3");
  });

  it("exports SQL NULL separately from the literal NULL and empty text", () => {
    const csv = toCsv(["a", "b", "c"], [["NULL", "NULL", ""]], [[true, false, false]]);
    expect(csv.text).toBe('a,b,c\n,NULL,""');
    expect(csv.notice).toBe("");
  });

  it("counts formula-like labels and skips nulls and signed numbers", () => {
    const csv = toCsv(["@id", "value"], [["+10", "-n/a"], ["+44 20", "=ignored"]], [[false, false], [false, true]]);
    expect(csv.text).toBe("'@id,value\n+10,'-n/a\n'+44 20,");
    expect(csv.notice).toContain("apostrophe to 3 cells ");
  });

  it("sorts long integers and decimal fractions without losing precision", () => {
    const rows = [["9007199254740993"], ["9007199254740992"], ["-1.000000000000000001"], ["-1.000000000000000002"], ["-0.0"], ["0"]];
    expect(sortIndices(rows, { col: 0, dir: 1 })).toEqual([3, 2, 4, 5, 1, 0]);
  });

  it("does not coerce id-like strings to numbers (GRID-2)", () => {
    const rows = [["007"], ["1"], ["010"]];
    const order = sortIndices(rows, { col: 0, dir: 1 });
    // Leading-zero codes sort lexically, not numerically.
    expect(order.map((i) => rows[i][0])).toEqual(["007", "010", "1"]);
  });

  it("sortIndices orders real numbers numerically and is a permutation", () => {
    const rows = [["10"], ["2"], ["1"]];
    const order = sortIndices(rows, { col: 0, dir: 1 });
    expect(order.map((i) => rows[i][0])).toEqual(["1", "2", "10"]);
    expect([...order].sort()).toEqual([0, 1, 2]);
  });
});

describe("lang", () => {
  it("detects tabular by basename, not a dotted directory (COR-15)", () => {
    expect(isTabular("a.b.dir/file.csv")).toBe(true);
    expect(isTabular("weird.csv/notdata.txt")).toBe(false);
  });

  it("maps language by extension", () => {
    expect(languageForPath("src/x.ts")).toBe("typescript");
    expect(languageForPath("go.mod")).toBe("go");
  });
});
