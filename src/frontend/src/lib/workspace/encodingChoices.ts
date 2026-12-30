// The legacy wire value means the editor recovered a byte per character.
// It cannot establish which code page originally produced those bytes.
export const unknownEncoding = "latin-1";

const sourceEncodings = [
  { id: "windows-1250", label: "Windows-1250" },
  { id: "windows-1251", label: "Windows-1251" },
  { id: "windows-1252", label: "Windows-1252" },
  { id: "iso-8859-1", label: "Latin-1" },
  { id: "shift-jis", label: "Shift JIS" },
  { id: "gbk", label: "GBK" },
];

const saveEncodings = [
  { id: "utf-8", label: "UTF-8" },
  { id: "utf-8-bom", label: "UTF-8 with BOM" },
  { id: "utf-16le", label: "UTF-16 LE" },
  { id: "utf-16be", label: "UTF-16 BE" },
  { id: "iso-8859-1", label: "Latin-1" },
];

export function encodingLabel(id: string) {
  if (id === unknownEncoding) return "Unknown 8-bit";
  return [...sourceEncodings, ...saveEncodings].find((entry) => entry.id === id)?.label ?? id;
}

export function encodingChoices(current: string) {
  const unknown = current === unknownEncoding;
  const reopen = unknown || sourceEncodings.some((item) => item.id === current)
    ? sourceEncodings.map((item) => ({ ...item, reopen: true })) : [];
  const save = unknown ? [] : saveEncodings
    .filter((entry) => !reopen.some((choice) => choice.id === entry.id))
    .map((entry) => ({ ...entry, reopen: false }));
  return [...reopen, ...save];
}

export function isSourceEncoding(encoding: string | undefined): encoding is string {
  return sourceEncodings.some((choice) => choice.id === encoding);
}
