import { useState } from "react";
import { BigFile } from "../../../api/services";
import BigToolsCsvExportActions from "./BigToolsCsvExportActions";
import {
  BIG_TOOLS_COLUMN_DOM_LIMIT,
  BIG_TOOLS_IDENTIFIER_INPUT_LIMIT,
  BIG_TOOLS_VALUE_INPUT_LIMIT,
  boundedBigToolsText,
  normalizeBigToolsCsvProfile,
  type BigToolsCsvProfile,
} from "./bigToolsPresentation";

import type { DataToolActions } from "./dataToolActions";

const FILTER_OPS = ["contains", "eq", "ne", "gt", "lt", "empty", "nonempty"];
const maskDescriptions: Record<string, string> = {
  null: "Clear the selected cells.",
  fixed: "Use the same replacement text in every selected cell.",
  hash: "Use a new key per export. Equal values still match within the export. Empty cells stay empty.",
  email: "Keep the first character and the email domain. Mask other nonempty values completely.",
};
const REDACT_MODES = Object.keys(maskDescriptions);
const profileValuePreview = (value: string) => {
  const clipped = boundedBigToolsText(value, 160);
  return clipped.length < value.length ? `${clipped}…` : value;
};

interface CsvToolsProps extends DataToolActions {
  readOnly?: boolean;
  columns: string[];
  delim: string;
  hasHeader: boolean;
  sourceGeneration: number;
}

export default function CsvTools({
  fileId, columns, sourceGeneration, delim, hasHeader, unavailable: inspectionUnavailable, readOnly = false, run, runInspection,
}: CsvToolsProps) {
  const unavailable = inspectionUnavailable || readOnly;
  const [fCol, setFCol] = useState(0);
  const [fOp, setFOp] = useState("contains");
  const [fVal, setFVal] = useState("");
  const [filterFirstRow, setFilterFirstRow] = useState(false);
  const [fNeg, setFNeg] = useState(false);
  const [dedupeKey, setDedupeKey] = useState(-1);
  const [sampleInput, setSampleInput] = useState("10");
  const everyN = Number(sampleInput);
  const validSample = /^\d+$/.test(sampleInput) && Number.isSafeInteger(everyN) && everyN >= 2;
  const [preview, setPreview] = useState<{ table: string; create: boolean; text: string } | null>(null);
  const [keep, setKeep] = useState(() => new Set(columns.map((_, index) => index)));
  const [redact, setRedact] = useState<Set<number>>(new Set());
  const [preserveHeader, setPreserveHeader] = useState(false);
  const [redactMode, setRedactMode] = useState("null");
  const [redactRepl, setRedactRepl] = useState("");
  const [addColumnValue, setAddColumnValue] = useState("");
  const [sqlTable, setSqlTableName] = useState("data");
  const [includeCreate, setIncludeCreate] = useState(true);
  const [numberKeys, setNumberKeys] = useState(false);
  const [profile, setProfile] = useState<BigToolsCsvProfile | null>(null);

  const visibleColumns = columns.slice(0, BIG_TOOLS_COLUMN_DOM_LIMIT);
  const omittedColumns = columns.length - visibleColumns.length;
  const toggle = (set: Set<number>, i: number, setter: (s: Set<number>) => void) => {
    const next = new Set(set);
    if (next.has(i)) next.delete(i);
    else next.add(i);
    setter(next);
  };

  const colOptions = visibleColumns.map((c, i) => (
    <option key={i} value={i}>
      {c || `col ${i + 1}`}
    </option>
  ));


  return (
    <div className="bigtools__grid">
      {readOnly && <p className="bigtools__hint" role="note">Inspection only. Save a copy as UTF-8 and reopen it to export or harvest matches.</p>}
      <div className="bigtools__tool">
        <p className="bigtools__hint">CSV output uses UTF-8 without a BOM and normalizes embedded CRLF to LF. JSONL and MySQL preserve embedded CRLF. Spreadsheet formulas are preserved. Check the delimiter and header before exporting.</p>
        <b>Filter rows</b>
        {!hasHeader && (
          <label className="bigtools__check">
            <input type="checkbox" checked={filterFirstRow} onChange={(event) => setFilterFirstRow(event.target.checked)} />
            Filter row 1 as data. If it contains headings, select Header row instead.
          </label>
        )}
        {(fOp === "gt" || fOp === "lt") && <p className="bigtools__hint">Only decimal values can be compared. A blank or nonnumeric cell stops the export.</p>}
        <div className="bigtools__row">
          <select aria-label="Filter column" value={fCol} onChange={(e) => setFCol(+e.target.value)}>{colOptions}</select>
          <select aria-label="Filter operation" value={fOp} onChange={(e) => setFOp(e.target.value)}>
            {FILTER_OPS.map((o) => (
              <option key={o} value={o}>
                {o}
              </option>
            ))}
          </select>
          {fOp !== "empty" && fOp !== "nonempty" && (
            <input
              aria-label="Filter comparison value"
              maxLength={BIG_TOOLS_VALUE_INPUT_LIMIT}
              value={fVal}
              onChange={(e) =>
                setFVal(
                  boundedBigToolsText(e.target.value, BIG_TOOLS_VALUE_INPUT_LIMIT),
                )
              }
              placeholder="value"
            />
          )}
          <label className="bigtools__check">
            <input type="checkbox" checked={fNeg} onChange={(e) => setFNeg(e.target.checked)} /> negate
          </label>
          <button className="btn" aria-label="Run CSV row filter" disabled={unavailable || (!hasHeader && !filterFirstRow)} onClick={() => void run("Filter", () => BigFile.CsvFilterViaDialog(fileId, sourceGeneration, delim, hasHeader, fCol, fOp, fVal, fNeg))}>
            Filter
          </button>
        </div>
      </div>

      <div className="bigtools__tool bigtools__half">
        <b>Dedupe rows</b>
        <p className="bigtools__hint">Up to 1,000,000 distinct keys or 256 MiB of key data, whichever comes first.</p>
        {dedupeKey >= 0 && <p className="bigtools__hint">Rows with blank keys are kept.</p>}
        <div className="bigtools__row">
          <select aria-label="Dedupe column" value={dedupeKey} onChange={(e) => setDedupeKey(+e.target.value)}>
            <option value={-1}>Whole row</option>
            {colOptions}
          </select>
          <button className="btn" aria-label="Run CSV deduplication" disabled={unavailable} onClick={() => void run("Dedupe", () => BigFile.CsvDedupeViaDialog(fileId, sourceGeneration, delim, hasHeader, dedupeKey))}>
            Dedupe
          </button>
        </div>
      </div>

      <div className="bigtools__tool bigtools__half">
        <b>Sample (every Nth row)</b>
        <div className="bigtools__row">
          <input
            aria-label="Sample every Nth row"
            type="number"
            min={2}
            value={sampleInput}
            onChange={(event) => setSampleInput(event.target.value)}
            aria-invalid={!validSample}
            style={{ width: 70 }}
          />
          <button className="btn" aria-label="Run CSV sampling" disabled={unavailable || !validSample} onClick={() => void run("Sample", () => BigFile.CsvSampleViaDialog(fileId, sourceGeneration, delim, hasHeader, everyN))}>
            Sample
          </button>
        </div>
      </div>

      <div className="bigtools__tool">
        <b>Keep columns</b>
        <div className="bigtools__cols">
          {visibleColumns.map((c, i) => (
            <label key={i} className="bigtools__check">
              <input type="checkbox" checked={keep.has(i)} onChange={() => toggle(keep, i, setKeep)} /> {c || `col ${i + 1}`}
            </label>
          ))}
        </div>
        <button className="btn" disabled={unavailable || keep.size === 0} onClick={() => void run("Keep columns", () => BigFile.CsvProjectViaDialog(fileId, sourceGeneration, delim, [...keep].sort((a, b) => a - b)))}>
          Write projected CSV
        </button>
        {omittedColumns > 0 && (
          <p className="bigtools__hint" role="note">
            Column controls materialize the first {BIG_TOOLS_COLUMN_DOM_LIMIT} columns;{" "}
            {omittedColumns} additional columns remain kept by projection and excluded from
            redaction.
          </p>
        )}
      </div>

      <div className="bigtools__tool">
        <b>Add constant column</b>
        <div className="bigtools__row">
          <input
            aria-label="Constant value for added CSV column"
            maxLength={BIG_TOOLS_VALUE_INPUT_LIMIT}
            value={addColumnValue}
            onChange={(event) =>
              setAddColumnValue(
                boundedBigToolsText(event.target.value, BIG_TOOLS_VALUE_INPUT_LIMIT),
              )
            }
            placeholder="constant value"
          />
          <button
            type="button"
            className="btn"
            aria-label="Add constant column to a new CSV file"
            disabled={unavailable}
            onClick={() =>
              void run("Add column", () =>
                BigFile.CsvAddColumnViaDialog(
                  fileId,
                  sourceGeneration,
                  delim,
                  columns.length,
                  addColumnValue,
                ),
              )
            }
          >
            Write CSV with added column
          </button>
        </div>
        <p className="bigtools__hint" role="note">
          The value is inserted at column {columns.length + 1} in each row
          {hasHeader ? ", including the header row where it becomes the new column name" : ""}.
        </p>
      </div>

      <div className="bigtools__tool">
        <b>Mask selected columns</b>
        <p className="bigtools__hint">{maskDescriptions[redactMode]}</p>
        <p className="bigtools__hint">
          {hasHeader && preserveHeader ? "Row 1 will be copied unchanged." : "Masking starts at row 1, including any detected headings."}
        </p>
        {omittedColumns > 0 && <p className="bigtools__hint">The last {omittedColumns} columns are outside the selection and will stay unmasked.</p>}
        {hasHeader && (
          <label className="bigtools__check">
            <input
              type="checkbox"
              checked={preserveHeader}
              disabled={unavailable}
              onChange={(event) => setPreserveHeader(event.target.checked)}
            />
            I checked row 1. Keep it unchanged as a header.
          </label>
        )}
        <div className="bigtools__cols">
          {visibleColumns.map((c, i) => (
            <label key={i} className="bigtools__check">
              <input type="checkbox" checked={redact.has(i)} onChange={() => toggle(redact, i, setRedact)} /> {c || `col ${i + 1}`}
            </label>
          ))}
        </div>
        <div className="bigtools__row">
          <select aria-label="Redaction mode" value={redactMode} onChange={(e) => setRedactMode(e.target.value)}>
            {REDACT_MODES.map((m) => (
              <option key={m} value={m}>
                {m}
              </option>
            ))}
          </select>
          {redactMode === "fixed" && (
            <input
              aria-label="Fixed redaction replacement"
              maxLength={BIG_TOOLS_VALUE_INPUT_LIMIT}
              value={redactRepl}
              onChange={(e) =>
                setRedactRepl(
                  boundedBigToolsText(e.target.value, BIG_TOOLS_VALUE_INPUT_LIMIT),
                )
              }
              placeholder="replacement"
            />
          )}
          <button
            className="btn"
            aria-label="Run CSV redaction"
            disabled={unavailable || redact.size === 0}
            onClick={() =>
              void run("Redact", () =>
                BigFile.CsvRedactViaDialog(
                  fileId,
                  sourceGeneration,
                  delim,
                  hasHeader && preserveHeader,
                  [...redact].sort((a, b) => a - b).map((i) => ({ index: i, mode: redactMode })),
                  redactRepl,
                ),
              )
            }
          >
            Mask
          </button>
        </div>
      </div>

      <div className="bigtools__tool">
        <b>CSV → MySQL</b>
        <p className="bigtools__hint">New columns use LONGTEXT. Long headings are shortened to 64 characters and duplicates receive numeric suffixes. Preview the names before exporting. Text values preserve embedded CRLF and work with either backslash-escape SQL mode. Import into an empty target table.</p>
        <div className="bigtools__row">
          <input
            aria-label="SQL table name"
            maxLength={BIG_TOOLS_IDENTIFIER_INPUT_LIMIT}
            value={sqlTable}
            onChange={(e) =>
              setSqlTableName(
                boundedBigToolsText(
                  e.target.value,
                  BIG_TOOLS_IDENTIFIER_INPUT_LIMIT,
                ),
              )
            }
            placeholder="table name"
          />
          <label className="bigtools__check">
            <input type="checkbox" checked={includeCreate} onChange={(e) => setIncludeCreate(e.target.checked)} /> CREATE TABLE
          </label>
          <button
            className="btn"
            disabled={inspectionUnavailable || !sqlTable.trim()}
            onClick={() => void runInspection("profile", async () => {
              const sample = await BigFile.CsvToSQLPreview(fileId, delim, sqlTable, hasHeader, includeCreate);
              if (sample.generation !== sourceGeneration) throw new Error("Source changed. Reopen data tools.");
              return { table: sqlTable, create: includeCreate, text: sample.text };
            }, setPreview)}
          >
            Preview MySQL
          </button>
          <button className="btn" aria-label="Convert CSV to SQL file" disabled={unavailable || !sqlTable.trim()} onClick={() => void run("CSV→SQL", () => BigFile.CsvToSQLViaDialog(fileId, sourceGeneration, delim, sqlTable, hasHeader, includeCreate))}>
            Convert
          </button>
        </div>
        {preview && preview.table === sqlTable && preview.create === includeCreate && (
          <>
            <div className="bigtools__hint">Sample of up to 20 rows. The full export validates every row.</div>
            <pre className="bigtools__preview">{preview.text || "No SQL generated from this sample."}</pre>
          </>
        )}
      </div>

      <div className="bigtools__tool">
        <b>Export</b>
        <p className="bigtools__hint">JSONL keys follow column order. Repeated names receive suffixes such as _2 and _3.</p>
        <BigToolsCsvExportActions
          disabled={unavailable}
          numberKeys={numberKeys}
          onNumberKeysChange={setNumberKeys}
          onExportJSONL={() =>
            void run("Export JSONL", () =>
              BigFile.CsvExportJSONLViaDialog(
                fileId,
                sourceGeneration,
                delim,
                hasHeader,
                numberKeys,
              ),
            )
          }
        />
      </div>

      <div className="bigtools__tool">
        <b>Profile columns</b>
        <button
          className="btn"
          disabled={inspectionUnavailable}
          onClick={() =>
            void runInspection(
              "profile",
              async () => {
                const value = normalizeBigToolsCsvProfile(
                  await BigFile.CsvProfile(fileId, delim, hasHeader),
                );
                if (value.generation !== sourceGeneration) {
                  throw new Error(
                    "CSV profile belongs to a stale source generation. Reopen the tools.",
                  );
                }
                return value;
              },
              setProfile,
            )
          }
        >
          Profile
        </button>
        {profile && (
          <>
            <div className="bigtools__hint" role="status">
              {profile.recordsScanned.toLocaleString()} rows scanned
              {profile.truncated ? " (bounded sample)" : ""}
              {profile.raggedRows > 0
                ? ` · ${profile.raggedRows.toLocaleString()} ragged rows`
                : ""}
            </div>
            {profile.columns.length === 0 ? (
              <div className="bigtools__dim">No profile columns returned.</div>
            ) : (
              <table className="bigtools__table">
                <caption className="sr-only">Bounded CSV column profile</caption>
                <thead>
                  <tr>
                    <th scope="col">column</th>
                    <th scope="col">type</th>
                    <th scope="col">null</th>
                    <th scope="col">distinct</th>
                    <th scope="col">min</th>
                    <th scope="col">max</th>
                  </tr>
                </thead>
                <tbody>
                  {profile.columns.slice(0, BIG_TOOLS_COLUMN_DOM_LIMIT).map((c, i) => (
                    <tr key={i}>
                      <td>{c.name}</td>
                      <td>{c.sqlType}</td>
                      <td>{c.null.toLocaleString()}</td>
                      <td>
                        {c.distinct.toLocaleString()}
                        {c.distinctCapped ? "+" : ""}
                      </td>
                      <td>{profileValuePreview(c.min)}</td>
                      <td>{profileValuePreview(c.max)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
            <div className="bigtools__hint">Min/max previews show up to 160 characters. Source values are unchanged.</div>
            {profile.columns.length > BIG_TOOLS_COLUMN_DOM_LIMIT && (
              <div className="bigtools__hint">
                Profile renders the first {BIG_TOOLS_COLUMN_DOM_LIMIT} columns;{" "}
                {profile.columns.length - BIG_TOOLS_COLUMN_DOM_LIMIT} are omitted.
              </div>
            )}
          </>
        )}
      </div>
    </div>
  );
}
