import type { RescoreInfo, VerifyReportResponse } from "@/lib/api";
import { antiCheatCodeMeta } from "@/lib/report-view";

export type VerifyState = "idle" | "loading" | "verified" | "superseded" | "tampered" | "error";

// Maps a /verify response to the banner state. A tampered flag always wins;
// a valid original signature on a since-rescored report is "superseded"
// (neutral notice), never the red tampered state.
export function resolveVerifyState(res: VerifyReportResponse | null | undefined): VerifyState {
  if (!res) return "error";
  if (res.tampered) return "tampered";
  if (res.verified) return res.superseded ? "superseded" : "verified";
  return "tampered";
}

function finiteScore(value: unknown): number | null {
  return typeof value === "number" && Number.isFinite(value) ? Math.round(value) : null;
}

export interface RescoreSignalItem {
  code: string;
  /** zh source label for tr(); falls back to the raw code when unknown */
  label: string;
  known: boolean;
}

function uniqueCodes(list: string[] | null | undefined): string[] {
  const out: string[] = [];
  const seen = new Set<string>();
  for (const raw of list ?? []) {
    const code = typeof raw === "string" ? raw.trim() : "";
    if (!code || seen.has(code)) continue;
    seen.add(code);
    out.push(code);
  }
  return out;
}

export function rescoreSignalItems(list: string[] | null | undefined): RescoreSignalItem[] {
  return uniqueCodes(list).map((code) => {
    const meta = antiCheatCodeMeta(code);
    return meta ? { code, label: meta.label, known: true } : { code, label: code, known: false };
  });
}

export interface RescoreSummary {
  from: number;
  to: number;
  delta: number;
  mode: "anticheat" | "full";
  added: RescoreSignalItem[];
  removed: RescoreSignalItem[];
  fromVersion: string;
  toVersion: string;
  at: string;
}

// Normalizes verdict.rescore; returns null when the block is absent or unusable.
export function summarizeRescore(rescore: RescoreInfo | null | undefined): RescoreSummary | null {
  if (!rescore || typeof rescore !== "object") return null;
  const from = finiteScore(rescore.from_score);
  const to = finiteScore(rescore.to_score);
  if (from === null || to === null) return null;
  return {
    from,
    to,
    delta: to - from,
    mode: rescore.mode === "full" ? "full" : "anticheat",
    added: rescoreSignalItems(rescore.added),
    removed: rescoreSignalItems(rescore.removed),
    fromVersion: (rescore.from_scoring_version || "").trim(),
    toVersion: (rescore.version || "").trim(),
    at: (rescore.at || "").trim(),
  };
}

export interface SupersededCopy {
  oldScore: number | null;
  newScore: number | null;
}

export function supersededScores(data: VerifyReportResponse | null | undefined): SupersededCopy {
  return {
    oldScore: finiteScore(data?.original_score),
    newScore: finiteScore(data?.score),
  };
}
