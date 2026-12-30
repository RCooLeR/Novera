# Changelog

Novera has no supported public release yet. Git history records earlier
development builds.

## [Unreleased]

### Added

- The Daylight workbench places the conversation between folder navigation
  and the active tool. Workspace presets, light and dark themes, keyboard
  navigation and adjustable panels let you adapt the layout.
- Ask and Agent keep separate conversations within up to eight session tasks.
  Each task keeps its draft and plan while you work in the same folder.
- The editor can recover in-memory drafts after a window reload. Large-file
  recovery lets you copy staged changes even when the original has moved.
  Unsaved edits are lost when the application exits.
- Settings can back up and reset an unreadable credential store. Saved keys
  and passwords must be entered again after reset.
- **Help → About Novera → Third-party notices** shows bundled dependency
  versions, sources and notice texts offline.

### Changed

- The desktop build uses Go 1.27.5 and Wails 3.1.0 across the host,
  frontend runtime and binding generator. Build from the repository root
  with Task. Direct Go commands use the `src` directory.
- Review typed SQL before changing folders and review commit drafts before
  quitting. File changes on disk refresh clean editors and flag conflicts
  for unsaved work. CSV exports let you choose a new output path.
- Large-file Edit follows the visible rows. Resume returns to the previous
  edit. Save as copy checks the destination again before publishing.
- The viewer handles growing logs, long lines and damaged text more reliably.
  Encoding guesses for damaged text are limited to reading and searching.

### Security

- Folder trust gates Git, the terminal and Agent tools. On Windows, Agent
  commands reject UNC and WSL share paths before approval.
- Commit review checks the branch and staged content again. Staging refuses
  operations requiring repository hooks or filters. Use a terminal when a
  repository requires those programs or commit signing.
- Database approvals identify the SQLite source and row limit. Unexpected
  tool arguments are rejected. Read-only queries preserve filters after
  comments. Workbook previews bound the XML they parse.
- Release packaging requires validation of the tagged revision. Public
  distribution remains disabled pending the release checklist.

### Fixed

- Folder changes no longer leave the file tree stuck on its initial rows.
  Watcher shutdown no longer holds the save lock while waiting for delivery.
- Follow shows the last log entry after a refresh with reduced motion enabled.
  Searching near the end of a large file keeps the match in view.
- CSV exports to JSONL and MySQL preserve embedded CRLF. SQL fixtures can
  sample large INSERT and REPLACE statements with a bounded row prefix.
- Failed folder opens preserve trust and Agent history when the original
  folder remains active. A slow restore can be skipped.
- Stale large-file stages and discards are rejected. An editor reload keeps
  the selected source encoding, and a recreated file requires a new path
  check. SQL and CSV tools reject unsupported transformations before writing
  output when they cannot preserve source semantics.

[Unreleased]: https://github.com/RCooLeR/Novera/commits/HEAD
