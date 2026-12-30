import { useMemo, useState } from "react";
import { BigFile } from "../../../api/services";
import {
  BIG_TOOLS_IDENTIFIER_INPUT_LIMIT,
  BIG_TOOLS_SQL_ROW_LIMIT,
  bigToolsSqlTableCapabilities,
  sqlRowCount,
  boundedBigToolsText,
  normalizeBigToolsSqlLint,
  pageMatchingStrings,
  type BigToolsSqlLint,
  type BigToolsSqlTable,
} from "./bigToolsPresentation";

import type { DataToolActions } from "./dataToolActions";
import { sqlReplacementIssue } from "./sqlReplaceCapability";

interface SqlToolsProps extends DataToolActions {
  tables: BigToolsSqlTable[];
  analyzeSql: () => Promise<void>;
  analysisReady: boolean;
  analysisLoading: boolean;
  analysisDependentUnavailable: boolean;
  sqlReplaceReason: string;
}

export default function SqlTools({
  fileId, tables, analyzeSql, analysisReady, analysisLoading, analysisDependentUnavailable,
  sqlReplaceReason, unavailable, run, runInspection,
}: SqlToolsProps) {
  // SQL tool params
  const [table, setTable] = useState("");
  const [tableFilter, setTableFilter] = useState("");
  const [tablePage, setTablePage] = useState(0);
  const [reshapeMode, setReshapeMode] = useState("single");
  const [batchInput, setBatchInput] = useState("500");
  const [fixtureInput, setFixtureInput] = useState("50");
  const batchSize = reshapeMode === "multi" ? sqlRowCount(batchInput) : 1;
  const fixtureRows = sqlRowCount(fixtureInput);
  const [findStr, setFindStr] = useState("");
  const [replStr, setReplStr] = useState("");
  const [reCase, setReCase] = useState(false);
  const [reWhole, setReWhole] = useState(false);
  const replaceIssue = sqlReplaceReason || sqlReplacementIssue(findStr, replStr);
  const [lint, setLint] = useState<BigToolsSqlLint | null>(null);

  const tableNames = useMemo(() => tables.map((candidate) => candidate.name), [tables]);
  const tableWindow = useMemo(
    () => pageMatchingStrings(tableNames, tableFilter, tablePage),
    [tableFilter, tableNames, tablePage],
  );
  const selectedTableName = tableWindow.items.includes(table)
    ? table
    : (tableWindow.items[0] ?? "");
  const selectedTable = tables.find((candidate) => candidate.name === selectedTableName) ?? null;
  const selectedTableCapabilities = bigToolsSqlTableCapabilities(selectedTable);

  return (
    <>
      <div className="bigtools__tool">
        <b>Analyze dump</b>
        <button
          type="button"
          className="btn"
          aria-label={analysisReady ? "Re-analyze SQL dump" : "Analyze SQL dump"}
          disabled={unavailable}
          onClick={() => { setLint(null); void analyzeSql(); }}
        >
          {analysisLoading
            ? "Analyzing..."
            : analysisReady
              ? "Re-analyze"
              : "Analyze"}
        </button>
        {!analysisReady && !analysisLoading && (
          <p className="bigtools__hint" role="note">
            Analysis is required only for lint, schema/export, split, and fixture tools.
            Find/replace and reshape can run without it. Use a single database.
            Analysis stops at 10,000 tables or 1,000,000 regions. Custom delimiters,
            routines and unsupported executable comments can stop the whole scan.
          </p>
        )}
      </div>
      <div className="bigtools__hint" role="note">
        Table exports include only analyzed CREATE, INSERT, and REPLACE statements.
        Keep the MySQL or MariaDB header when using backslash escapes.
        Ambiguous quotes in unmarked dumps can stop the scan.
        Review keys, character sets, time zones and SQL modes before importing.
        Session settings, ALTER, DROP, triggers and routines are excluded.
      </div>
      <div className="bigtools__tool">
        <b>Lint dump</b>
        <button
          className="btn"
          disabled={analysisDependentUnavailable}
          onClick={() =>
            void runInspection(
              "lint",
              async () => normalizeBigToolsSqlLint(await BigFile.SqlLint(fileId)),
              setLint,
              true,
            )
          }
        >
          Lint
        </button>
        {lint && (
          <ul className="bigtools__lint">
            {lint.findings.length === 0 && <li className="bigtools__dim">No issues found.</li>}
            {lint.findings.map((f, i) => (
              <li key={i} className={f.severity === "warn" ? "bigtools__warn" : ""}>
                <b>{f.title}</b> — {f.detail}
              </li>
            ))}
          </ul>
        )}
      </div>

      <div className="bigtools__tool">
        <b>Extract table</b>
        <div className="bigtools__row">
          <input
            type="search"
            maxLength={BIG_TOOLS_IDENTIFIER_INPUT_LIMIT}
            aria-label="Filter analyzed SQL tables"
            placeholder="Filter tables"
            value={tableFilter}
            disabled={analysisDependentUnavailable}
            onChange={(e) => {
              setTableFilter(
                boundedBigToolsText(
                  e.target.value,
                  BIG_TOOLS_IDENTIFIER_INPUT_LIMIT,
                ),
              );
              setTablePage(0);
            }}
          />
          <select
            aria-label="Analyzed SQL table"
            value={selectedTableName}
            disabled={analysisDependentUnavailable || tableWindow.items.length === 0}
            onChange={(e) => setTable(e.target.value)}
          >
            {tableWindow.items.map((t) => (
              <option key={t} value={t}>
                {t}
              </option>
            ))}
          </select>
          <button
            className="btn"
            disabled={
              analysisDependentUnavailable || !selectedTableCapabilities.extract
            }
            onClick={() =>
              void run(
                "Extract table",
                () => BigFile.SqlExtractTableViaDialog(fileId, selectedTableName),
                true,
              )
            }
          >
            Whole
          </button>
          <button
            className="btn"
            title={
              selectedTable && !selectedTableCapabilities.schema
                ? "This table has no analyzed CREATE TABLE region."
                : "Extract this table's analyzed CREATE TABLE region."
            }
            disabled={
              analysisDependentUnavailable || !selectedTableCapabilities.schema
            }
            onClick={() =>
              void run(
                "Extract schema",
                () => BigFile.SqlExtractSchemaViaDialog(fileId, selectedTableName),
                true,
              )
            }
          >
            Schema
          </button>
          <button
            className="btn"
            title={
              selectedTable && !selectedTableCapabilities.data
                ? "This table has no analyzed INSERT or REPLACE region."
                : "Extract this table's analyzed INSERT and REPLACE regions."
            }
            disabled={
              analysisDependentUnavailable || !selectedTableCapabilities.data
            }
            onClick={() =>
              void run(
                "Extract data",
                () => BigFile.SqlExtractDataViaDialog(fileId, selectedTableName),
                true,
              )
            }
          >
            Data
          </button>
        </div>
        <div className="bigtools__row" aria-label="Analyzed SQL table pages">
          <button
            type="button"
            className="btn"
            disabled={tableWindow.page === 0}
            onClick={() => setTablePage((page) => Math.max(0, page - 1))}
          >
            Previous tables
          </button>
          <span className="bigtools__dim">
            {tableWindow.matches.length.toLocaleString()} matching · page{" "}
            {tableWindow.page + 1} of {tableWindow.pageCount}
          </span>
          <button
            type="button"
            className="btn"
            disabled={tableWindow.page + 1 >= tableWindow.pageCount}
            onClick={() =>
              setTablePage((page) => Math.min(tableWindow.pageCount - 1, page + 1))
            }
          >
            Next tables
          </button>
        </div>
      </div>

      <div className="bigtools__tool">
        <b>Whole-dump exports</b>
        <p className="bigtools__hint">Split creates one file per table and a JSON manifest of filenames and SHA-256 checksums. Completed files remain if a later export stops. Choose a new folder before retrying.</p>
        <div className="bigtools__row">
          <button
            type="button"
            className="btn"
            disabled={analysisDependentUnavailable}
            title="Write analyzed CREATE TABLE regions for every discovered table."
            onClick={() =>
              void run(
                "Extract whole schema",
                () => BigFile.SqlExtractSchemaViaDialog(fileId, ""),
                true,
              )
            }
          >
            Write whole schema
          </button>
          <button
            type="button"
            className="btn"
            disabled={analysisDependentUnavailable}
            onClick={() =>
              void run(
                "Split by table",
                () => BigFile.SqlSplitByTableViaDialog(fileId),
                true,
              )
            }
          >
            Write one file per table
          </button>
        </div>
      </div>

      <div className="bigtools__tool">
        <b>Reshape INSERTs</b>
        <div className="bigtools__row">
          <select aria-label="INSERT reshape mode" value={reshapeMode} onChange={(e) => setReshapeMode(e.target.value)}>
            <option value="single">single (one row / INSERT)</option>
            <option value="multi">multi (batched)</option>
          </select>
          {reshapeMode === "multi" && (
            <input
              aria-label="Rows per reshaped INSERT"
              type="number"
              min={1}
              max={BIG_TOOLS_SQL_ROW_LIMIT}
              value={batchInput}
              aria-invalid={batchSize === null}
              onChange={(e) => setBatchInput(e.target.value)}
              style={{ width: 80 }}
            />
          )}
          <button className="btn" aria-label="Run SQL INSERT reshape" disabled={unavailable || batchSize === null}
            onClick={() => batchSize !== null && void run("Reshape", () => BigFile.SqlReshapeInsertsViaDialog(fileId, reshapeMode, batchSize))}>
            Reshape
          </button>
        </div>
        <p className="bigtools__hint" role="note">
          Batches can reach 8 MiB. Check the server packet limit before import. Reshaping changes statement grouping. Use it only when statement-level triggers,
          transaction boundaries, rollback behavior, and database side effects are
          acceptable.
        </p>
      </div>

      <div className="bigtools__tool">
        <b>Sample fixture</b>
        <p className="bigtools__hint">
          Copies the first INSERT or REPLACE … VALUES rows per table. The requested rows must fit
          in the first 8 MiB of each sampled statement. Unsupported syntax stops the export.
        </p>
        <p className="bigtools__hint">
          Fixtures contain real data and may omit parent rows. REPLACE can overwrite existing rows
          on import. Review sensitive data before sharing.
        </p>
        <div className="bigtools__row">
          <input
            aria-label="Fixture rows per table"
            type="number"
            min={1}
            max={BIG_TOOLS_SQL_ROW_LIMIT}
            value={fixtureInput}
            aria-invalid={fixtureRows === null}
            onChange={(e) => setFixtureInput(e.target.value)}
            style={{ width: 80 }}
          />{" "}
          rows / table
          <button
            className="btn"
            aria-label="Create SQL sample fixture"
            disabled={analysisDependentUnavailable || fixtureRows === null}
            onClick={() =>
              fixtureRows !== null && void run(
                "Fixture",
                () => BigFile.SqlSampleFixtureViaDialog(fileId, fixtureRows),
                true,
              )
            }
          >
            Create fixture
          </button>
        </div>
      </div>

      <div className="bigtools__tool">
        <b>Find / replace → new SQL file</b>
        <div className="bigtools__row">
          <input aria-label="Find SQL text" value={findStr} onChange={(e) => setFindStr(e.target.value)} placeholder="find text" />
          <input aria-label="Replace SQL text with" value={replStr} onChange={(e) => setReplStr(e.target.value)} placeholder="replace with" />
        </div>
        <div className="bigtools__row">
          <label className="bigtools__check">
            <input type="checkbox" checked={reCase} onChange={(e) => setReCase(e.target.checked)} /> ignore ASCII case
          </label>
          <label className="bigtools__check">
            <input type="checkbox" checked={reWhole} onChange={(e) => setReWhole(e.target.checked)} /> whole word
          </label>
          <button className="btn" aria-label="Replace SQL text into a new file" disabled={unavailable || Boolean(replaceIssue) || !findStr} onClick={() => void run("Replace", () => BigFile.SqlReplaceViaDialog(fileId, findStr, replStr, false, reCase, reWhole))}>
            Replace
          </button>
        </div>
        <p className="bigtools__hint" role="note">
          {replaceIssue ||
            "Searches single-quoted SQL text only. Skips comments, identifiers, double quotes, brackets and binary literals. PHP keys and class names stay unchanged. Base64 and JSON escapes are not decoded."}
        </p>
        {!replaceIssue && <p className="bigtools__hint">
          Backslash escapes require a MySQL or MariaDB dump header. Ambiguous syntax and unsupported serialization stop the export. Check the copy before importing.
        </p>}
        {reWhole && <p className="bigtools__hint">Punctuation at either end already marks a word boundary. Letters, digits, marks and underscores continue the word.</p>}
      </div>
    </>
  );
}
