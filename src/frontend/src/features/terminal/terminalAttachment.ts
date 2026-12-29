import { Events } from "@wailsio/runtime";

let attachment: Promise<void> | undefined;

export function attachTerminalRenderer(): Promise<void> {
  if (attachment) return attachment;
  // The document has one epoch, even if React remounts its components.
  const token = String(performance.timeOrigin);
  attachment = new Promise<void>((resolve, reject) => {
    const off = Events.On("term:renderer-attached", ({ data }: { data: unknown }) => {
      if ((Array.isArray(data) ? data[0] : data) !== token) return;
      cleanup();
      resolve();
    });
    const timeout = setTimeout(() => {
      cleanup();
      reject(new Error("The terminal host did not acknowledge this window."));
    }, 5_000);
    const cleanup = () => {
      clearTimeout(timeout);
      off();
    };
    void Events.Emit("term:renderer-ready", token).catch((error: unknown) => {
      cleanup();
      reject(error);
    });
  });
  void attachment.catch(() => { attachment = undefined; });
  return attachment;
}
