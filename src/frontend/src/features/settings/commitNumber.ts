export function commitNumber(input: HTMLInputElement, current: number, save: (value: number) => void) {
  const entered = input.valueAsNumber;
  const next = Number.isFinite(entered)
    ? Math.max(Number(input.min), Math.min(Number(input.max), Math.round(entered)))
    : current;
  input.value = String(next);
  if (next !== current) save(next);
}
