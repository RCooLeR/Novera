# Large-file engine

Novera is designed to inspect and transform large logs, SQL dumps, and delimited
files without loading the entire source into one application buffer. On the
large-file route, bounded, line-aligned read windows cross the Go↔JavaScript
bridge rather than whole-file content. Practical limits still depend on the
operation, record and line structure, filesystem, address space, available
memory, and free disk space; Novera does not promise support for every file size.

The engine in [src/internal/bigfile/](../src/internal/bigfile/) and parts of
the renderer were ported from Quarry. Novera commit `5485a49fc22a` introduced
the port and `70e34eafc59f` synchronized further changes. These commits
identify the code in Novera. The original Quarry revisions, redistribution
rights and applicable notices still need confirmation before distribution.
The Go and npm dependency inventory does not cover this source port.

## How files are routed

When a file is opened from the tree (`store.openFile`):

- **Tabular** (`.csv`, `.tsv`, `.xlsx`, `.xlsm`) → the analytics grid
  (`TableView`), which streams a sliding row window and colours CSV/TSV columns
  with a rainbow palette.
- **Over 64 MiB or binary** → the big-file viewer (`BigFileView`), backed by the
  streaming engine.
- **Otherwise** → the Monaco editor.

## Viewer (`BigFileView`)

Windowed scrolling keeps only a ring of rows near the viewport in the DOM (the
engine serves text windows with a strict 1 MiB raw-source maximum and 64 KiB hex
windows). The active read/bridge window is bounded, but total work and storage
are not constant:
background indexes, cached metadata, very long records, transform state, OS
cache, output files, and recovery data can grow with the source or operation.
Features:

- **Line numbers** — a sparse line index builds in the background for local
  files. The gutter marks estimates with `≈`. Jumping to a distant line can
  take several bounded scans. Resume the lookup to continue from its last
  position. If indexing fails, use the retry control in the viewer.
- **In-file search** supports case-insensitive Unicode literals in UTF-8
  within the bounded regex limits. Other encodings may require Match case
  for non-ASCII searches.
- **Go to** line number, `0x` byte offset, or percent.
- **Viewer encoding** shows the automatic guess and confidence. Choose
  UTF-8, UTF-16LE, UTF-16BE, Windows-1251 or Windows-1252 for reading and
  search. Ambiguous text opens in hex until you choose. A byte order mark
  takes precedence. Finish editing, clear staged changes and close other
  views of this file before switching. Return to Auto to use eligible
  editing and transform tools.
- **Hex view** opens automatically for binaries. When you follow a growing
  log, the viewer waits three seconds after a growth refresh to start a new
  line index. Repeated refreshes cancel the pending scan. Line estimates
  may persist while the file grows.
- **Per-line syntax highlighting** for ~45 languages plus a dedicated SQL
  highlighter ([lineHighlight.ts](../src/frontend/src/features/bigfile/viewer/lineHighlight.ts)),
  tokenised per line so a collapsed/truncated long line never bleeds colour.

### Search semantics and remaining limit

Search and Harvest accept regular expressions whose maximum match fits in
1 MiB of UTF-8. Use finite repeats such as `id=\d{1,20}` or `error.{0,200}timeout`.
Unbounded repeats (`*`, `+`, `{n,}`), empty matches and boundary assertions
(`^`, `$`, `\A`, `\z`, `\b`, `\B`) are unavailable. Plain Search All counts
overlapping matches, so `aa` in `aaaa` gives three literal hits and two regex hits.

Forward bounded regex search preserves whole-buffer non-overlapping match
alignment across chunks. Whole-word plain search preserves multibyte delimiter
boundaries, and dense searches observe cancellation between matches.

Backward regex search still evaluates non-overlapping matches within each read
window. Repeated overlapping candidates can therefore produce different
offsets when chunk alignment changes. For example, searching for `aa` in a
long run of `a` characters can pair the same characters differently at a
window boundary. Use a forward scan for a consistent non-overlapping sequence.

### Text-window contract

The primary text-window RPCs use one encoding-aware document path:

- `GetWindow` and `GetNextWindow` decode a bounded range; `GetPrevWindow` must
  end exactly at the current window start, and `GetTailWindow` must end exactly
  at the retained generation's EOF.
- A zero byte budget selects the 1 MiB default. Negative budgets and requests
  above 1 MiB are rejected rather than clamped.
- UTF-8, UTF-16LE/BE, and Windows-1251 windows are decoded on complete source
  character and newline boundaries. A budget too small for one complete source
  character fails instead of emitting a replacement character.
- The response remains capped at 2,000 logical rows. Long-line visual slices
  are budgeted separately so they cannot consume the logical-row allowance and
  leave a gap before a previous/tail anchor.
- The frontend verifies that a previous response is exactly adjacent before it
  can prepend rows.

Focused regressions cover alternating forward/backward navigation across the
supported encodings, mixed newline forms, one-byte UTF-16 budget rejection,
blank LF/CRLF and UTF-16 rows, UTF-8 BOM-only input, and 1,999 dense rows
followed by a sliced long line.

### Retained-source and index-cache checks

Window reads check the open file and pathname before and after I/O. When
a log grows, the viewer can retry a read within the original size after
checking the same file identity and a sample of up to 64 KiB at the start.
That retry bypasses cached chunks and line anchors. The sample cannot rule
out edits elsewhere in the file. Search, editing and exports still require
the original source version. Follow retries a transient change on the next
poll and stops after four consecutive source-change failures.

Files up to 16 MiB can reuse saved line indexes after the path, size,
modification time, stride, completion state, bounds and full SHA-256 digest
match. Larger files build their indexes in memory as the scan progresses
and skip persistent index reads and writes. Long lines get additional byte
anchors within the same limit of 250,000 anchors.

External-modification inspection does more than compare path metadata. It opens
the current path as a regular file, reads the bounded metadata sample, and then
revalidates the reopened descriptor against the current pathname, including
identity, size, and modification time. Rename/recreate and path-exchange races
are handled distinctly: stable rename/recreate is reported as an identity
change, while a path exchange during the sample read fails instead of returning
metadata for the wrong file.

One limitation remains: ordinary viewer/search `ValidateUnchanged` checks do not
have a platform mutation-generation token. A same-size in-place rewrite whose
timestamp is deliberately restored can evade normal polling/window stale
detection. Full-digest index-cache hydration and output-publication source
expectations are stronger, but navigation/search still need a platform mutation
token or verified-block handshake to close this gap.

## Editing

Editable for UTF-8 / ASCII files with LF line endings (byte-exact round-trip is
only guaranteed there). Entering edit mode first runs `PrepareEditSession`, a
cancellable, progress-reporting job that fingerprints the complete retained
source once. At most four prepared edit sessions may be retained. Subsequent
`StageEdit` calls authenticate only the bounded source blocks they consume;
they do not hide another whole-file scan behind every keystroke.

**Edit** opens at the first visible row. **Earlier** and **Later** stage
the current text before moving through the edited file. **Done** returns
to the original file. Use **Compare the last edited window** to inspect
both versions, or **Resume** to return to the most recent edit.

Edits are **staged** in a bounded piece table. The limit is 4,096 changed
regions. Repeatedly editing the same region no longer consumes a history
entry for every typing pause. Each change must match the revision shown in
the editor. The editor exposes **Save as
copy** (`SaveCopyViaDialog`), which asks the native save dialog for the
destination and streams the edited file to a new atomic output while leaving
the source untouched. The dialog approval binds the exact file generation,
piece-table session, and edit revision; changes made while the dialog is open
invalidate that approval. Leaving edit mode calls `ReleaseCleanEditSession`.
A saved copy marks its revision clean. The viewer keeps staged edits
available until discard or release.

If another program changes the source, saving a complete copy is blocked.
After a window reload, the recovered edits banner is available even on
Welcome. Reopen an unchanged source to resume, or copy the edits from the
banner if the file is missing or changed. Quitting Novera loses these edits.
Use **Recover staged edits** to copy surviving replacements in UTF-8 pages
of up to 64 KiB. **Copy with offsets** includes the original half-open byte
range and replacement text as JSON. A deletion has an empty replacement.
Copy any unstaged typing separately from the editor before discarding.
Recovery reads only staged bytes and cannot reconstruct the old file.

Direct in-place replacement is not exposed in the product UI. The internal
`SavePatch` RPC remains only as a hard-disabled compatibility boundary and
rejects before looking up a file session. Normal browsing, search, preview, and
save-as-copy do not mutate the source.

## CSV and TSV table previews

Browsing, sorting and background row counting enforce the same 16 MiB
logical record ceiling as the streaming tools, including quoted newlines.
A UTF-8 BOM is skipped only at the start of the file. Index offsets still
refer to the original bytes. If parsing or counting fails, choose **Open
in large-file viewer** to inspect the source in text or hex. Use the
encoding selector for a file that requires a different interpretation.

## Data tools (`BigToolsModal`)

**Tools → Data Tools (big-file CSV/SQL)…** opens the active CSV or SQL file.
For a text file with a `.txt` or `.text` extension, select **Read as** to choose CSV or
SQL. Each transform writes a new file. Choose an unused name even when the
native save dialog offers to replace an existing file.

- **CSV** — filter, dedupe, sample, keep columns, mask cells, CSV to MySQL,
  JSONL export, column profile. SQLite/XLSX controls are intentionally absent.
- **SQL dumps** — lint, extract table (whole / schema-only / data-only), split by
  table, reshape INSERTs, sample fixture, and serialization-aware plain
  find/replace. Regex replacement and cleanup presets are intentionally absent.
- **Supported CSV/SQL files** — regex harvest (one match per line).

The panel limits the number of columns, warnings, profiles and tables shown
at once. Check the delimiter and header before exporting. A mask can leave
identifying information, including email domains or repeated values.

CSV profiles and header-aware exports count data rows. **Keep columns** and
**Add column** count every record, including the header. A plus sign beside
a distinct count marks a lower bound. The schema keeps leading-zero
identifiers as text. Review inferred types before importing.

JSONL and MySQL exports preserve embedded CRLF in quoted cells. MySQL uses
UTF-8 hex literals for text so backslash handling does not change the value.
CSV rewrites can normalize embedded CRLF to LF.

### Choosing a tool for a dump

| Source | Supported operation | Limits |
| --- | --- | --- |
| MySQL | The large-file analyzer recognizes the standard three-comment `CREATE ALGORITHM`, `DEFINER`, `VIEW` sequence. Lint counts the definer. | The sequence must fit in 16 KiB. A view is excluded from table slices. The separate workspace splitter can reject executable view definitions. |
| MariaDB | The large-file analyzer recognizes supported sandbox headers and table statements. | Custom delimiters, procedures and other executable directives may stop analysis. |
| PostgreSQL | Workspace extraction and splitting recognize matching `\restrict` and `\unrestrict` lines, text `COPY` blocks and supported table indexes. Use qualified names when schemas share a table name. | The large-file analyzer recognizes paired restriction lines but does not parse arbitrary client commands or `COPY` data. Use the workspace tools for text `COPY`. |
| SQLite | Open the database through the read-only database panel. FTS5 and R*Tree tables can be queried. | A database in WAL mode needs its complete file set or a consistent standalone backup. The dump tools do not run SQLite shell scripts. |

The large-file fixture tool takes the first requested rows per table from
`INSERT … VALUES` and `REPLACE … VALUES` statements. It checks each sampled
statement through its end, even when the statement exceeds 8 MiB. The prefix
through the last requested row must fit within 8 MiB. If it does not fit,
export smaller batches and retry. Unsupported forms such as an upsert suffix
stop the export. Statements after the quota are not sampled.

Fixtures may omit parent rows. They preserve `REPLACE`, which can overwrite
existing rows. Review the SQL and test it against a disposable database.

SQL analysis accepts up to 10,000 tables and 1,000,000 statement regions.
Use a single UTF-8 database dump. Client scripts, stored routines, custom
delimiters and unsupported executable comments can stop the whole analysis.
Extracts, splits and fixtures carry a warning in SQL comments. They omit
session state, later indexes, ALTER statements, triggers and routines.
Inspect warnings about skipped UPDATE, DELETE and TRUNCATE statements.
Use the exact table name and qualifier shown in the analysis. Ambiguous
selection labels stop the export.
Restore the original client encoding, time zone, SQL mode and constraint
settings before importing. Table character sets alone cannot tell you the
encoding of the statements. Fixtures contain real rows.

A completed split writes `quarry-sql-extract-manifest.json` for compatibility.
It lists filenames without directories, source offsets and SHA-256 checksums
of the exported files. Review table and file names before sharing it.
If a split stops early, completed files remain. Retry in a new folder.

On Windows, the system removes unfinished staged exports when their writer
process exits. A power loss, an interruption during final publication or a
crash on another platform can still leave a file beside the destination as
`.<filename>.novera-*` or `.novera-bigfile-*.tmp`. Check for active jobs
in all instances before inspecting these files. Their contents may be
incomplete and can include sensitive source data.

The viewer streams the input. Deduplication keeps up to 1,000,000 distinct
keys or 256 MiB of key data in memory. Exceeding either limit stops the
export before publication. CSV to MySQL aims for INSERT statements of
about 1 MiB. A larger row can use its own statement within the hard size
limit. Check the destination server's packet limit before importing.
Other transforms can retain record- or batch-sized state and
all output operations need free space for an operation-owned temporary file
plus the final artifact.

CSV inspect, schema, preview, profile, and grid responses carry the retained
file generation. Grid cursors are authenticated to the file, generation,
delimiter, and logical-record position; transforms reject a missing or stale
generation before opening a save dialog and revalidate it before publication.
The grid can decode UTF-8, UTF-16LE/BE, Windows-1251 and Windows-1252. Artifact
transforms currently require UTF-8/ASCII input and fail before output creation
for unsupported source encodings instead of producing a corrupt copy.

The parser-authenticated `GetCsvGrid` RPC, full CSV-to-SQL configuration/preview
RPCs, and two-source SQL schema-diff RPC are implemented and bound, but dedicated
Big Tools controls for those optional surfaces are not currently exposed. The
visible CSV-to-SQL action uses the simpler conversion path.

Plain SQL find/replace checks decoded single-quoted text in UTF-8 dumps and
writes a new copy. The receipt counts replacements and the text values checked.
It also counts skipped comments, quoted or bracketed regions and binary
literals. These are counts of regions, not matches. Double-quoted MySQL values
and PostgreSQL array contents inside brackets are outside the search.

For supported PHP/WordPress serialization, Novera updates string values and
recalculates byte lengths while preserving keys, property names, class names
and enum identities. It does not search inside decoded Base64, hex or JSON
escapes. Check the output before using it for a migration.

Editing a backslash-escaped value requires a recognized MySQL or MariaDB dump
banner. Replacement text cannot contain backslashes, NUL or Control-Z. Regex,
detected custom delimiters and routines, ambiguous escapes and malformed
matching serialized payloads stop the export. A decoded literal is limited to
32 MiB. Error offsets are zero-based bytes in the original dump unless the
message explicitly refers to decoded bytes. Ignore case applies to ASCII.
Whole word checks adjacent characters only at word-character edges, so a
URL ending in a slash can match the start of a longer path.

## Index storage and remote files

Opening a file can read up to 1 MiB for the initial sample. For detected
network files Novera defers the full line scan until you explicitly request
it. That index stays in memory for the current version. A Windows cloud
placeholder marked offline must be made available locally first. Filesystems
and sync clients can hide their remote status. Searching, editing and data
tools may still read the whole source.

In **Settings → Large files**, disable **Keep line indexes on this device**
to stop saving new indexes. Existing caches remain until you clear them.
**Clear saved indexes** removes recognized managed indexes across folders
and leaves source files, unrelated files and legacy storage alone. Current
indexes omit the source path and use a source-specific fingerprint. Older
indexes can contain full source paths. Novera skips a cache write if it
would exceed 256 saved indexes or 256 MiB in the managed index folder.
The in-memory index still works. Clear saved indexes to reclaim space,
including for sources that have moved or been deleted. A plausible cache
hit still requires reading the source to verify its contents.

## State location and legacy migration

When enabled, persistent line-index caches live in
the OS user configuration directory under `Novera/bigfile`. Set
`NOVERA_BIGFILE_HOME` only when an explicit portable/test location is required.
That override is the sole destination for new state. To keep an explicit
location isolated, setting it disables implicit `~/.quarry` discovery; set
`QUARRY_HOME` as well when a specific legacy directory should be imported.

Older builds used `QUARRY_HOME` or `~/.quarry`. The desktop app can read
eligible legacy indexes from those locations. It does not migrate settings
from an earlier standalone large-file engine.
A legacy line-index cache is reused only when its version, source path,
size, modification time, bounded sample hash and completed flag match.
The desktop viewer does not produce a separate large-file diagnostic log
or import an old log.

Novera leaves legacy `.quarry.*` recovery files untouched. The application
does not discover or open them for recovery and has no controls to resume,
apply or delete an interrupted replacement.

The Big Tools export panel exposes JSONL only. SQLite and XLSX publication
remains fail-closed and those controls are intentionally absent until their
output paths have end-to-end publication guarantees.

## Architecture (`src/internal/bigfile/`)

| Package | Role |
| --- | --- |
| `document` + `lineindex` | Bounded file reads, chunk cache, sparse line index |
| `session` | Open-file registry handing opaque ids to the frontend |
| `manualedit` | Piece-table edit staging (undo/redo, bounded insert buffer) |
| `inplace` | Internal legacy recovery-journal reader; no recovery mutation controls are exposed in the UI |
| `encodingx` | Encoding detection + codecs (UTF-8/16, Windows-125x) |
| `search` / `replace` | Streaming, time-bounded search and replace |
| `plugins/csv`, `plugins/sql/*` | CSV dialect/schema/profile, SQL analyse/extract/reshape/schema diff; unsafe cleanup presets remain disabled |

`src/internal/bigfile/fileservice*.go` is the Wails-bound surface;
[src/main.go](../src/main.go) registers it via
`bigfile.NewFileService()`. The bound methods serve windows, search, edit
staging, saves, hex, and CSV/SQL transforms. Bound request/response DTOs are
size-limited; output-producing operations return metadata rather than output
file contents.
