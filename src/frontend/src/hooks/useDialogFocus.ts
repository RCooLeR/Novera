import { useEffect, useRef, type RefObject } from "react";

const FOCUSABLE =
  'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

/** Focus containment, Escape handling, and return-focus for a modal dialog. */
export function useDialogFocus(
  open: boolean,
  onEscape: () => void,
  initialFocus?: RefObject<HTMLElement | null>,
  fallbackFocus?: string,
): RefObject<HTMLDivElement | null> {
  const dialogRef = useRef<HTMLDivElement | null>(null);
  const escapeRef = useRef(onEscape);
  escapeRef.current = onEscape;

  useEffect(() => {
    if (!open) return;
    const returnFocus = document.activeElement as HTMLElement | null;
    const frame = requestAnimationFrame(() => {
      const dialogs = document.querySelectorAll('[aria-modal="true"]');
      if (dialogs[dialogs.length - 1] !== dialogRef.current) return;
      const first = dialogRef.current?.querySelector<HTMLElement>(FOCUSABLE);
      (initialFocus?.current ?? first ?? dialogRef.current)?.focus();
    });
    const onKeyDown = (event: KeyboardEvent) => {
      const focusedDialog = document.activeElement?.closest('[aria-modal="true"]');
      const dialogs = document.querySelectorAll('[aria-modal="true"]');
      const top = focusedDialog ?? dialogs[dialogs.length - 1];
      if (event.defaultPrevented || top !== dialogRef.current || top?.querySelector('[aria-modal="true"]')) return;
      if (event.key === "Escape") {
        event.preventDefault();
        escapeRef.current();
        return;
      }
      if (event.key !== "Tab") return;
      const items = Array.from(dialogRef.current?.querySelectorAll<HTMLElement>(FOCUSABLE) ?? []);
      if (!items.length) {
        event.preventDefault();
        dialogRef.current?.focus();
        return;
      }
      const first = items[0];
      const last = items[items.length - 1];
      if (event.shiftKey && (document.activeElement === first || document.activeElement === dialogRef.current)) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault();
        first.focus();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => {
      cancelAnimationFrame(frame);
      window.removeEventListener("keydown", onKeyDown);
      requestAnimationFrame(() => {
        const active = document.activeElement;
        const dialogs = document.querySelectorAll('[aria-modal="true"]');
        const nextDialog = dialogs[dialogs.length - 1];
        if (nextDialog && !nextDialog.contains(returnFocus)) return;
        if (active !== document.body && active?.isConnected) return;
        if (returnFocus?.isConnected && returnFocus !== document.body) returnFocus.focus();
        else if (fallbackFocus) document.querySelector<HTMLElement>(fallbackFocus)?.focus();
      });
    };
  }, [fallbackFocus, initialFocus, open]);

  return dialogRef;
}
