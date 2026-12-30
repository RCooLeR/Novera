export async function loadThirdPartyNotices(signal: AbortSignal): Promise<string> {
  const { default: url } = await import("virtual:novera-notices");
  const response = await fetch(url, { signal });
  if (!response.ok) throw new Error("Bundled notices unavailable");
  return response.text();
}
