import * as React from "react";

import { api, errorMessage, isImportActive, type ImportJob } from "@/lib/api";

export type ImportPhase = "idle" | "uploading" | "importing" | "done" | "failed";

export type ImportState = {
  phase: ImportPhase;
  fileName: string | null;
  job: ImportJob | null;
  error: string | null;
};

const IDLE: ImportState = { phase: "idle", fileName: null, job: null, error: null };
const POLL_MS = 1500;
const MAX_POLLS = 400; // ~10 min

export function isArchiveOrJson(file: File): boolean {
  return /\.(zip|json)$/i.test(file.name);
}

export function importStatusLabel(s: ImportState): string {
  switch (s.phase) {
    case "uploading":
      return "Uploading…";
    case "importing":
      return "Importing…";
    case "done": {
      const n = s.job?.notes_imported ?? 0;
      return `Ready — ${n} ${n === 1 ? "note" : "notes"} imported`;
    }
    case "failed":
      return s.error ?? "Import failed";
    default:
      return "";
  }
}

/** Uploads a .zip / .json export and polls the import job until it settles. */
export function useImportJob(onSettled?: (job: ImportJob) => void) {
  const [state, setState] = React.useState<ImportState>(IDLE);
  const aliveRef = React.useRef(true);
  const settledRef = React.useRef(onSettled);
  settledRef.current = onSettled;

  React.useEffect(() => {
    aliveRef.current = true;
    return () => {
      aliveRef.current = false;
    };
  }, []);

  const start = React.useCallback(async (file: File, target?: "imported" | "root") => {
    setState({ phase: "uploading", fileName: file.name, job: null, error: null });
    try {
      const accepted = await api.uploadImport(file, { target });
      if (!aliveRef.current) return;
      setState((s) => ({ ...s, phase: "importing" }));
      for (let i = 0; i < MAX_POLLS && aliveRef.current; i++) {
        await new Promise((r) => window.setTimeout(r, i === 0 ? 600 : POLL_MS));
        if (!aliveRef.current) return;
        const job = await api.getImport(accepted.import_id);
        if (!aliveRef.current) return;
        if (isImportActive(job)) {
          setState((s) => ({ ...s, phase: "importing", job }));
          continue;
        }
        if (job.status === "completed") {
          setState((s) => ({ ...s, phase: "done", job }));
        } else {
          setState((s) => ({ ...s, phase: "failed", job, error: job.error_message || "Import failed" }));
        }
        settledRef.current?.(job);
        return;
      }
      if (aliveRef.current) setState((s) => ({ ...s, phase: "failed", error: "Import is taking longer than expected. Check back shortly." }));
    } catch (err) {
      if (aliveRef.current) setState((s) => ({ ...s, phase: "failed", error: errorMessage(err) }));
    }
  }, []);

  const reset = React.useCallback(() => setState(IDLE), []);
  const busy = state.phase === "uploading" || state.phase === "importing";
  return { state, start, reset, busy };
}
