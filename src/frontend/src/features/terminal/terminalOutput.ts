const MAX_OUTPUT_BYTES = 64 * 1024;
const MAX_ENCODED_BYTES = Math.ceil(MAX_OUTPUT_BYTES / 3) * 4;

export function decodeTerminalOutput(data: string): Uint8Array {
  if (!data || data.length > MAX_ENCODED_BYTES) throw new Error("Invalid terminal output size.");
  const decoded = atob(data);
  if (decoded.length > MAX_OUTPUT_BYTES) throw new Error("Invalid terminal output size.");
  const bytes = new Uint8Array(decoded.length);
  for (let i = 0; i < decoded.length; i++) bytes[i] = decoded.charCodeAt(i);
  return bytes;
}
