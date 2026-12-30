// Workspace paths may also be names inherited from Object.prototype.
export function ownPathValue<T>(record: Record<string, T>, path: string): T | undefined {
  return Object.hasOwn(record, path) ? record[path] : undefined;
}
