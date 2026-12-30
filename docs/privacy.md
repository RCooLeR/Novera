# Novera privacy notice

Opening a folder allows Novera to read local files for browsing, search,
previews and indexing. You can work in a restricted folder. Granting trust
enables the terminal, Git and Agent tools. Commands run with your account's
permissions and can read other files, connect to services or change data.

## Connections

Novera connects to the model endpoint you configure. Model discovery can
contact the provider before you send a prompt. Ask sends your message,
recent task history and attachments you choose. Agent can send workspace
contents and tool results as it works. Approval for a command does not
cover what the provider retains. Check the endpoint and its privacy terms
before working with sensitive information.

Database connections send queries and credentials to the configured server.
Agent HTTP requests contact the reviewed destination. External links open
in your browser. Each service applies its own retention rules.

## Windows runtime

The app displays its interface with Microsoft Edge WebView2. Microsoft
collects required diagnostic data for the runtime. You can control optional
diagnostics in Windows under **Settings → Privacy & security → Diagnostics
& feedback**. A runtime crash can send Microsoft a memory dump that may
contain material displayed in the workbench. Novera does not supply a
custom WebView2 crash handler. See [Microsoft's WebView2 privacy documentation](https://learn.microsoft.com/en-us/microsoft-edge/webview2/concepts/data-privacy)
and the [Microsoft Privacy Statement](https://privacy.microsoft.com/privacystatement).

## Data on this computer

- Settings, recent folder paths, connection profiles and protected
  credentials live in the user configuration directory. On Windows this
  is `%APPDATA%/Novera`. Other programs running as you may be able to
  access saved data. Use the provider and connection controls to remove
  credentials. A credential reset leaves a backup to protect against
  accidental loss.
- Clear recent folders from Welcome. Use **Settings → Large files** to
  clear saved line indexes, which can include source paths. Workspace
  artifact records in `.novera/artifacts.json` may identify input and
  output files. Check them before sharing a project.
- Session tasks and in-memory recovery drafts disappear when the app exits.
  Clearing a task cannot recall data already sent or revert file changes.
  The separate Agent audit can contain file names. Clear it from the
  audit window after stopping active Agent work.
- The renderer keeps up to 32 diagnostic entries in memory. If the desktop
  host fails, it may write a time and category to `last-desktop-error.txt`.
  See the [diagnostics policy](diagnostics-policy.md) before sharing any
  support information.

Uninstalling can leave the configuration directory, WebView2 profile,
backups and project files on disk. See [local data and privacy](../README.md#local-data-and-privacy)
for storage locations and account-specific protections. Report sensitive
issues using the [private reporting instructions](../SECURITY.md).
