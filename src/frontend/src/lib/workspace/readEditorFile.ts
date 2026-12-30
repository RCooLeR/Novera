import { Workspace } from "../../api/services";
import { isSourceEncoding } from "./encodingChoices";

export async function readEditorFile(path: string, encoding?: string) {
  if (isSourceEncoding(encoding)) {
    try {
      return await Workspace.ReadFileWithEncoding(path, encoding);
    } catch {
      // A replaced file may no longer support the chosen source encoding.
      // Keep the ordinary detector as the fallback rather than losing access.
    }
  }
  return Workspace.ReadFile(path);
}
