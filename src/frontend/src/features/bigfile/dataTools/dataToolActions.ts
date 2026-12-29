import type { TransformResult } from "../../../api/services";

export interface DataToolActions {
  fileId: string;
  unavailable: boolean;
  run: (label: string, execute: () => Promise<TransformResult>, requiresAnalysis?: boolean) => Promise<void>;
  runInspection: <T>(
    channel: "profile" | "lint",
    load: () => Promise<T>,
    apply: (value: T) => void,
    requiresAnalysis?: boolean,
  ) => Promise<void>;
}
