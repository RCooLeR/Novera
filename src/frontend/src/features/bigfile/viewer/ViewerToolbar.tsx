import type { Dispatch, SetStateAction } from "react";
import { ArrowDownToLine, Binary, FileText, Pencil, Search as SearchIcon } from "lucide-react";
import type { BigFileMeta } from "../../../api/services";
import type { Mode } from "./useViewerPaging";
import type { useViewerNavigation } from "./useViewerNavigation";

function fmtBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  if (n < 1024 * 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(1)} MB`;
  return `${(n / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}

const encodings = ["UTF-8", "UTF-16LE", "UTF-16BE", "Windows-1251", "Windows-1252"];

function EncodingControl({ metadata, disabled, onChange }: {
  metadata: BigFileMeta | null;
  disabled: boolean;
  onChange: (encoding: string) => void;
}) {
  if (!metadata) return null;
  const { binary, encoding, editable, hasBOM, encodingOverride, encodingConfidence, encodingRequiresConfirmation } = metadata;
  const confidence = Number.isFinite(encodingConfidence) ? Math.round(encodingConfidence * 100) : null;
  const detected = encodingRequiresConfirmation ? "Uncertain" : encoding;
  const label = confidence === null ? detected : detected + " · " + confidence + "%";
  if (binary || hasBOM) {
    return <span className="bfv__badge">{binary ? "Binary" : encoding + " · BOM"}</span>;
  }
  return (
    <span className="bfv__badge">
      <select
        aria-label="Viewer encoding"
        className="bfv__encoding"
        title={disabled ? "Finish editing, indexing or following before changing encoding"
          : "Auto shows detection confidence. Choosing an encoding makes this view read-only."}
        disabled={disabled}
        value={encodingOverride || ""}
        onChange={(event) => onChange(event.target.value)}
      >
        <option value="">{encodingOverride ? "Auto" : "Auto · " + label}</option>
        {encodings.map((value) => <option key={value} value={value}>{value}</option>)}
      </select>
      {!editable && " · read-only"}
    </span>
  );
}

interface ViewerToolbarProps {
  name: string;
  metadata: BigFileMeta | null;
  binaryHint?: boolean;
  size: number;
  mode: Mode;
  approx: boolean;
  byteOffsets: boolean;
  navigation: ReturnType<typeof useViewerNavigation>;
  follow: boolean;
  setFollow: Dispatch<SetStateAction<boolean>>;
  editMode: boolean;
  hasStagedEdits: boolean;
  saving: boolean;
  changingEncoding: boolean;
  changeEncoding: (value: string) => void;
  switchMode: (value: Mode) => void;
  enterEdit: () => void;
  exitEdit: () => void;
}

export default function ViewerToolbar({
  name, metadata, binaryHint, size, mode, approx, byteOffsets, navigation, follow, setFollow, editMode,
  hasStagedEdits, saving, changingEncoding, changeEncoding, switchMode, enterEdit, exitEdit,
}: ViewerToolbarProps) {
  const { query, setQuery, regex, setRegex, caseSensitive, setCaseSensitive, clearFindContext, runFind,
    gotoVal, changeGoto, runGoto } = navigation;
  const binary = metadata?.binary ?? binaryHint;
  const editable = metadata?.editable;
  const ambiguous = metadata?.encodingRequiresConfirmation;
  return (
    <div className="bfv__bar" inert={changingEncoding}>
      <span className="bfv__name">{name}</span>
      <EncodingControl metadata={metadata} disabled={editMode || follow || saving || hasStagedEdits}
        onChange={changeEncoding} />
      <span className="bfv__size">{fmtBytes(size)}</span>
      {approx && mode === "text" && (
        <span className="bfv__approx" title="An @ marks a byte offset. Approximate line numbers use the nearest available index entries.">
          {byteOffsets ? "Byte offsets" : "≈ lines"}
        </span>
      )}
      <span className="bfv__spacer" />

      {!editMode && !binary && !ambiguous && (
        <div className="bfv__search">
          <SearchIcon size={13} className="bfv__searchicon" aria-hidden="true" />
          <input
            className="bfv__input"
            aria-label="Find in large file"
            placeholder="Find…"
            value={query}
            onChange={(e) => {
              clearFindContext();
              setQuery(e.target.value);
            }}
            onKeyDown={(e) => {
              if (e.key === "Enter") void runFind(e.shiftKey);
            }}
          />
          <button
            type="button"
            className={`bfv__opt${regex ? " on" : ""}`}
            aria-label="Use regular expression"
            aria-pressed={regex}
            title="Bounded regular expressions only. Use a finite repeat such as {1,100}."
            onClick={() => {
              clearFindContext();
              setRegex((value) => !value);
            }}
          >
            .*
          </button>
          <button
            type="button"
            className={`bfv__opt${caseSensitive ? " on" : ""}`}
            aria-label="Match case"
            aria-pressed={caseSensitive}
            title="Match case"
            onClick={() => {
              clearFindContext();
              setCaseSensitive((value) => !value);
            }}
          >
            Aa
          </button>
          <button type="button" className="bfv__btn" aria-label="Find previous match" title="Find previous" onClick={() => void runFind(true)}>
            ↑
          </button>
          <button type="button" className="bfv__btn" aria-label="Find next match" title="Find next" onClick={() => void runFind(false)}>
            ↓
          </button>
        </div>
      )}

      {!editMode && (
        <input
          className="bfv__input bfv__goto"
          aria-label="Go to line, hexadecimal byte offset, or percentage"
          placeholder="line / 0x / %"
          value={gotoVal}
          onChange={(e) => changeGoto(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter") void runGoto();
          }}
          title="Go to line number, 0xHEX offset, or percent"
        />
      )}

      {!editMode && !binary && !ambiguous && (
        <button
          type="button"
          className={`bfv__toggle${mode === "hex" ? " on" : ""}`}
          aria-label={mode === "hex" ? "Switch to text view" : "Switch to hex view"}
          aria-pressed={mode === "hex"}
          title="Toggle hex view"
          onClick={() => void switchMode(mode === "hex" ? "text" : "hex")}
        >
          {mode === "hex" ? <FileText size={14} /> : <Binary size={14} />}
        </button>
      )}
      {!editMode && (
        <button
          type="button"
          className={`bfv__toggle${follow ? " on" : ""}`}
          aria-label="Follow file tail"
          aria-pressed={follow}
          disabled={hasStagedEdits}
          title={hasStagedEdits ? "Clear staged edits before following the live file" : "Follow tail (live)"}
          onClick={() => setFollow((v) => !v)}
        >
          <ArrowDownToLine size={14} />
        </button>
      )}
      {!binary && (
        <button
          type="button"
          className={`bfv__toggle${editMode ? " on" : ""}`}
          aria-label={editMode ? "Finish editing large file" : "Edit large file"}
          aria-pressed={editMode}
          disabled={!editable || saving || ambiguous}
          title={metadata?.encodingOverride
            ? "Return to Auto to edit eligible files"
            : editable ? "Edit file" : "Editing requires UTF-8 or ASCII text with LF line endings"}
          onClick={() => (editMode ? void exitEdit() : void enterEdit())}
        >
          <Pencil size={14} />
        </button>
      )}
    </div>
  );
}
