# Novera

Novera is a local-first AI workbench for working with code, data files, SQL
dumps, databases, terminals, and local or OpenAI-compatible LLMs from one
desktop app.

The app is built with a native Go backend and a React/TypeScript frontend in
Wails v3. The backend owns filesystem, Git, terminal, database, LLM, and
mutation safety. The frontend provides the editor/workbench UI with Monaco,
xterm.js, virtualized grids, and generated Wails bindings.

## Daylight workspace

Start in **Tasks** to keep the conversation beside the active file. The left
sidebar also opens Files, Search, Source Control, Database and Artifacts.
Use the workspace controls to adjust pane widths, hide the conversation or
open the bottom panel. On narrow windows the navigation opens as a drawer.
Settings offers system, light and dark themes. Use **Settings → Large files**
to control local line-index storage or clear saved indexes. Workspace Search
and Problems report skipped files and folders and include a stop button.
Closing Go to File cancels an unfinished directory scan.

Source Control commits the staged snapshot you reviewed. A change to the
branch, staged paths, modes or file contents requires a refresh and another
review. Use Terminal when the repository requires hooks or commit signing.
Stage All excludes the workspace's `.novera` directory. Novera creates a
local `.gitignore` in new registry directories and preserves existing rules.
This does not remove previously tracked or staged files from Git.

**New task** keeps the current conversation, plan and draft in this folder
for the rest of the session. Switch after the current response finishes or
stop it first. The session holds up to eight tasks. Review the warning before
changing folders or quitting. Closing the folder or app clears these tasks.

## Current Capabilities

- Workspace explorer with lazy tree loading, new file/folder, rename, delete,
  stale-save protection, encoding conversion, and large/binary file handling.
- Monaco editor tabs, diff viewer, breadcrumbs, status bar, in-app
  File/Edit/View/Tools/Help menus, command palette, quick-open, and global
  workspace search. Save All writes eligible drafts. Save As and Save Copy
  require a new file name inside the workspace.
- For **Unknown 8-bit** text, use the encoding menu in the editor footer
  to reopen the original bytes as Windows-1250, Windows-1251, Windows-1252,
  Latin-1, Shift JIS or GBK. Check the decoded text before saving in a
  different encoding. Reopening requires an unchanged, clean buffer.
- The running desktop host keeps bounded copies of eligible unsaved text
  tabs in memory. After a renderer reload, recover them as separate drafts
  and use Save As. Recovery covers up to 16 buffers, 512 KiB each and
  4 MiB total including metadata. Sensitive paths, binary data and large
  files are excluded. Recent keystrokes may still be pending. Closing the
  folder, switching to another folder or exiting the host clears the copies.
- The large-file viewer has bounded windows, approximate and exact line
  numbers, search, line and byte jumps, hex view, follow-tail, automatic
  detection and a read-only encoding override. It includes per-line syntax
  highlighting, color-coded CSV grids and staged editing that leaves the
  source untouched. Practical limits
  depend on the operation, file structure, filesystem, memory, and free disk
  space. See [Large-file engine](docs/big-files.md).
- Animated boot splash shown over startup until the backend finishes
  initializing.
- Source Control panel with status, stage/unstage, commit, and changed-file
  diffs.
- Integrated terminal backed by a native PTY/ConPTY.
- Problems panel for TODO/FIXME/HACK/XXX and merge-conflict markers.
- AI Ask mode for chat against Ollama, OpenAI, or a custom OpenAI-compatible
  endpoint. Use the attachment control to include the active text file.
- AI Agent mode with contextual tool selection, approval-gated mutations,
  approval-gated HTTP requests, visible plan updates, audit log, Jobs log
  integration, and configurable runtime limits for slow local models.
- Data tools for CSV/TSV schema inference, CSV-to-SQL generation, SQL dump
  analysis, dump cleaning, table extraction, dump splitting, CSV projection,
  and constant-column export — plus a bounded, streaming Data Tools suite
  (Tools menu) for large CSV/SQL files. The large-file suite provides CSV
  filter/dedupe/sample/redact/profile, JSONL and CSV-to-SQL export, SQL
  lint/extract/split/reshape/sample, serialization-aware plain SQL
  find/replace, and regex harvesting. Large-file SQLite/XLSX export, structural
  cleanup presets, and regex SQL replacement remain disabled.
- SQLite file selection, schema browsing, read-only queries and virtualized
  results. PostgreSQL and MySQL profiles support connection testing. Queries
  and schema browsing on those network connections are disabled.
- Artifact registry for produced files and lineage/freshness tracking.

## Stack

- Go 1.27.5
- Wails v3.1.0
- React 19 + TypeScript 6 + Vite 8
- Monaco editor
- xterm.js
- Zustand
- lucide-react

## Prerequisites

- Go 1.27.5
- Node 24.22.3 or newer 24.x LTS with npm 11.x
- macOS 13 or later when building or running the macOS package
- Linux packages use GTK 4 and WebKitGTK 6.0 (Ubuntu 24.04+ or Debian 13+)
- Wails v3 and Task CLIs:

```powershell
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0
go install github.com/go-task/task/v3/cmd/task@v3.54.0
```

## Development

Run these commands from the repository root. Root Task commands delegate to the
application in `src/`; direct Go and Wails commands must run inside `src/`.

Install frontend dependencies and populate the pinned Go module cache.
Production builds collect the dependency notices offline from these caches.

```powershell
npm --prefix src/frontend ci
go -C src mod download
```

Run the app with hot reload:

```powershell
task dev
```

Run frontend checks:

```powershell
npm --prefix src/frontend run typecheck
npm --prefix src/frontend run test
npm --prefix src/frontend run test:notices
```

Run focused backend tests:

```powershell
Push-Location src
go test ./internal/settings ./internal/agent ./internal/datatools ./internal/db
Pop-Location
```

Build the embedded assets before running the full backend tests on a clean checkout.

```powershell
npm --prefix src/frontend run build
Push-Location src
go test . ./internal/... ./build/scripts/...
Pop-Location
```

## Build

Production Windows build:

```powershell
task build
```

The executable is written to:

```text
bin/Novera.exe
```

For a local unsigned installer build, install MakeNSIS and run `task package`
on Windows. Setup checks for the Microsoft Edge WebView2 Evergreen Runtime and
uses Microsoft's online bootstrapper when the runtime is missing. The portable
executable also requires WebView2. Uninstall removes the installed app and keeps
the Novera profile in `%APPDATA%\Novera` (including encrypted credentials,
settings, history and audit records), the WebView2 profile in
`%APPDATA%\Novera.exe`, and each workspace's `.novera` directory. To remove
saved credentials, clear them in the app before uninstalling.

For native Windows on ARM use `task windows:package ARCH=arm64`. Choose the
installer matching the machine architecture. ARM64 install and upgrade tests
remain outstanding.

### Target support status

- Windows, macOS, and Linux desktop source builds are the maintained CI targets.
  Public packaging is still frozen until the release gates described below are
  complete.
- iOS simulator and Android builds are experimental and are not CI-verified.
  Android production packaging fails closed until release signing and artifact
  verification exist; the explicitly named debug task is for local testing only.
  See [Android build status](src/build/android/README.md) for the current toolchain
  and the remaining Wails mobile-host/security blocker.
- Windows MSIX packaging is disabled until a reviewed Wails v3 configuration,
  signing identity, and clean-machine install/upgrade checks are committed. NSIS
  is the only selectable Windows package format. The MSIX files are placeholders.
- Linux ARM64 Docker builds use a target-platform image and reject runtime,
  compiler-target, or output-ELF mismatches. A real/emulated ARM64 launch test is
  still required before claiming platform support.
- Server mode remains disabled. A task's presence is not a support claim.

If Go service types or method signatures change, regenerate TypeScript bindings:

```powershell
Push-Location src
wails3 generate bindings -f '-tags production -trimpath -buildvcs=false -ldflags="-w -s -H windowsgui"' -clean=true -ts
Pop-Location
```

The generated bindings live in `src/frontend/bindings/` and are committed so the
frontend remains type-safe without requiring every contributor to regenerate
them before editing UI code.

## CI and Release

GitHub Actions runs CI on `master` and pull requests across Windows, macOS, and
Linux. Each runner installs the pinned Go, Node, Task, and Wails versions, then
runs backend tests, frontend checks, and a production build. Linux CI also
compares generated Windows bindings and builds unsigned x64 and ARM64 NSIS
installers for verification. Those packages are not published.

**Help → About Novera → Third-party notices** displays license texts and
source locations from the installed build. Production builds also emit
`THIRD-PARTY-NOTICES.txt` and `THIRD-PARTY-INVENTORY.json` for packaging.
The gated Windows release job requires signed applications and installers
for both architectures before preparing a draft.

Publication remains frozen. The release workflow runs CI and security checks
for the tagged revision. Packaging requires those checks and an additional
release gate that currently always fails. The historical local
`v0.1.0` tag points to an older workflow that lacks the gate. Leave historical
tags untouched during release preparation.

Follow the [release checklist](docs/release-checklist.md) to prepare a native
candidate from the exact reviewed commit. The repository owner chooses an
unused version tag and approves publication after validation.

## Project Layout

```text
Taskfile.yml                    Root build/dev/run and platform-task facade
.github/                        CI, release workflows, and contribution templates
docs/                           Architecture, runtime, and project policies
src/
  Taskfile.yml                  Application task definitions
  go.mod, go.sum                Go module and dependency lockfile
  main.go                       Wails bootstrap and service wiring
  secret_service.go             Narrow frontend-facing secret API
  shell_service.go              Native shell helpers and folder picker
  internal/
    agent/, llm/               Agent approvals/tool loop and provider integration
    bigfile/, datatools/        Bounded large-file engine and CSV/SQL tools
    db/, gitsvc/, terminal/     Database, Git, and PTY/ConPTY services
    workspace/, watcher/       Workspace containment and filesystem events
    secret/, settings/         Credentials and non-secret preferences
    artifacts/, jobs/          Artifact lineage and background-job ledger
    netsafe/, sqlguard/        Network and read-only SQL safety boundaries
  frontend/
    src/app/                    Workbench shell: title bar, side bar, panel, menus, bridge events
    src/features/               One folder per feature (editor, explorer, assistant, db, bigfile, ...)
    src/components/             Shared UI used by several features
    src/api/services.ts         Facade over the generated bindings
    src/state/                  App state: store.ts composes the slices in slices/
    src/lib/                    Shared helpers grouped by concern
    bindings/                   Committed generated Wails bindings
  build/                        Native build configuration and packaging assets
bin/                            Ignored build artifacts (still at repository root)
```

### Layout migration

The Go module, frontend, native assets, and application Taskfile moved under
`src/`. Update IDE module roots and local scripts that previously ran Go/Wails
from the repository root or npm from `frontend/`. Go import paths remain
`novera/...`; this is a repository-layout change, not a module rename. Root
`task build`, `task dev`, `task run`, and platform tasks remain the entry points,
and build artifacts remain under root `bin/`.

## Safety Model

Novera is local-first and intentionally conservative around user data:

- Workspace paths are resolved through containment checks before reads/writes.
- Saves are atomic and guarded by a revision hash to avoid stale clobbers.
- Windows protects saved credentials with per-user DPAPI. See [Local data and privacy](#local-data-and-privacy).
- Agent file changes, shell commands, database queries, connection and table
  listings, and outbound HTTP requests require explicit approval.
- On Windows, Agent commands require a folder opened through a drive letter.
  You can browse UNC and WSL share paths, but the Agent cannot run commands
  there. Use an explicit path such as `.\build.cmd` for a workspace script.
- Expand a tool outcome in the conversation to inspect its bounded output.
  The action audit stores operation metadata. Review the workspace, target
  and complete request before allowing a change.
- Denied agent actions stop the run cleanly instead of attempting fallback
  mutations.
- Database user queries pass `sqlguard` and run through read-only execution
  paths.
- Table and query-result CSV exports protect spreadsheets by prefixing
  formula-like cells with an apostrophe. This also changes ordinary text
  such as `@handle` and `-n/a`. The copy or export message counts changed
  cells, including headings. Signed numbers keep their original spelling.
  Use the source file when an exact copy is required.

See [Agent Runtime](docs/agent-runtime.md) for Agent mode behavior and tuning.

## Local data and privacy

Read the [privacy notice](docs/privacy.md) before opening sensitive files.
The Windows workbench uses Microsoft Edge WebView2. Microsoft collects
required runtime diagnostics and can receive crash dumps. Windows
**Diagnostics & feedback** controls optional diagnostic data.

**Before opening a folder**, check who controls it. The editor and local
search work with restricted folders. Trust enables capabilities such as
running Git, starting a terminal and using the Agent. A command runs with
your user permissions and may read files or contact services outside the
folder. Approval does not sandbox it.

**Before sending a message**, check the provider address and model shown
above the composer. Ask sends your request, recent Ask history in this task
and any text you attach. An attachment can include the path and the first
24,000 UTF-16 code units of the file. Agent can automatically read workspace
files and send their contents, tool results and task history to that provider.
Keep private data out of the workspace. A remote provider applies its own
retention rules. Clearing local history cannot recall a request already sent.
Review generated edits, queries and answers for errors before using them.

- Windows stores user configuration under %APPDATA%/Novera. The encrypted
  values in `secrets.json` use Windows DPAPI for the current account. Programs
  running as that user can decrypt them. They do not appear in Windows
  Credential Manager. On other
  supported desktop systems the application uses an encrypted store with
  a master key in the OS keyring. Remove saved keys or passwords through the
  respective provider or connection controls.
- On Welcome, **Clear list** removes saved recent folder paths and the last
  startup path. It leaves files on disk. **Clear task** removes the selected
  conversation, draft and plan. It does not revert work already performed.
- The Agent audit stores action metadata in `agent-audit.jsonl` in the user
  configuration directory. It can include file and folder names. Keep
  this file private. It compacts from 8 MiB to a recent 4 MiB window.
  Open **Agent audit log → Clear history** to clear the retained log across
  folders after stopping active Agent work.
- Some exports and artifact actions record file names and source information
  in .novera/artifacts.json under the workspace. Review that file before
  sharing a workspace. Data exports and sample fixtures may contain real
  source values. Check the output before sharing it, including row one and
  any columns left unmasked.
- [Large-file storage](docs/big-files.md) describes local indexes and caches.
  [Diagnostics](docs/diagnostics-policy.md) describes support data. Uninstalling
  the program can leave user configuration and workspace data in place.

This development build has no automatic updater. Use **About → Releases** to
check published versions. Report sensitive issues privately following
[SECURITY.md](SECURITY.md). For an unsafe Agent result, stop the task and
provide the build identity, the action type and a small synthetic example.
Omit actual paths, data, credentials and conversations from reports.

## Runtime Settings

Settings are stored under the OS user config directory, for example
`%AppData%/Novera/settings.json` on Windows. Credential material is stored
separately by the secret service. If Novera cannot read the settings, it
keeps the existing file and blocks provider requests. Restore access or use
a compatible settings file, then retry in Settings. Settings from an older
unversioned installation are supported.

If credential storage reports that `secrets.json` is unreadable, first
check access under the original user account and restart Novera. For a
confirmed corrupt or undecryptable store, **Back up and reset credentials**
moves the original file into a new `credentials-unreadable-…` folder next to
it. It leaves connections and workspaces in place. You must re-enter all
required provider keys and database passwords. Protect that backup like
the original file. A transient read failure does not enable this action.

Persistent large-file indexes use `Novera/bigfile` under the same OS config
root. You can redirect this storage with `NOVERA_BIGFILE_HOME`. When an
index is missing, Novera can reuse a matching cache from `QUARRY_HOME`
or the former `~/.quarry` directory. Existing Novera state wins and the
legacy input is left untouched.
Setting `NOVERA_BIGFILE_HOME` disables implicit `~/.quarry` discovery unless
`QUARRY_HOME` is also set explicitly. Novera leaves existing `.quarry.*`
recovery sidecars untouched. The current recovery controls read only edits
held in the running Novera process. They cannot import those sidecars.

Important local-LLM controls:

- Provider defaults: new installs start on local Ollama at
  `http://localhost:11434/v1` with `gemma4:12b-it-q8_0`; OpenAI and custom
  OpenAI-compatible providers keep their model choice explicit.
- Request timeout: per LLM request/agent completion timeout.
- Tool output chars: maximum tool result text sent back to the model.
- Step batch: how many tool rounds run before asking whether to continue.
- Max steps: hard runaway limit for one agent run.
- History window: number of recent assistant/tool rounds sent to the model.
- Command timeout: maximum duration for one approved shell command.

## Repository Hygiene

Generated and local-only folders are ignored:

- `bin/`
- `src/frontend/dist/`
- `src/frontend/node_modules/`
- `.task/`
- `.gotmp/`
- `.idea/`
- `.claude/`
- `.tmp-test-files/`

Do not commit local datasets, generated build outputs, IDE metadata, or
temporary LLM/tool scratch files.

## Project policies

- [Security reporting and supported versions](SECURITY.md)
- [Contribution requirements](CONTRIBUTING.md)
- [Curated changelog](CHANGELOG.md)
- [Community conduct](CODE_OF_CONDUCT.md)
- [Release checklist](docs/release-checklist.md)
- [Wails runtime containment and upgrade policy](docs/wails-runtime-policy.md)
- [Large-file performance evidence](docs/performance.md)
- [Privacy notice](docs/privacy.md)
- [Diagnostics and support-data policy](docs/diagnostics-policy.md)
