"use client";
import { useEffect, useState } from "react";
import { getSiteStats, SiteStats } from "@/lib/api";

export type SiteStatsState =
  | { status: "loading"; data: null }
  | { status: "ready"; data: SiteStats }
  | { status: "error"; data: null };

const REFRESH_MS = 45000;

function nonNegInt(v: unknown): number | null {
  return typeof v === "number" && Number.isSafeInteger(v) && v >= 0 ? v : null;
}

export function parseSiteStats(raw: unknown): SiteStats | null {
  if (!raw || typeof raw !== "object") return null;
  const r = raw as Record<string, unknown>;
  const today = nonNegInt(r.today);
  const total = nonNegInt(r.total);
  const todayWeb = nonNegInt(r.today_web);
  const todayAPI = nonNegInt(r.today_api);
  const totalWeb = nonNegInt(r.total_web);
  const totalAPI = nonNegInt(r.total_api);
  if (
    today === null ||
    total === null ||
    todayWeb === null ||
    todayAPI === null ||
    totalWeb === null ||
    totalAPI === null
  ) {
    return null;
  }
  return {
    today,
    total,
    today_web: todayWeb,
    today_api: todayAPI,
    total_web: totalWeb,
    total_api: totalAPI,
    day: typeof r.day === "string" ? r.day : "",
    timezone: typeof r.timezone === "string" ? r.timezone : "UTC+8",
  };
}

function sameStats(a: SiteStats | null, b: SiteStats): boolean {
  return (
    a !== null &&
    a.today === b.today &&
    a.total === b.total &&
    a.today_web === b.today_web &&
    a.today_api === b.today_api &&
    a.total_web === b.total_web &&
    a.total_api === b.total_api &&
    a.day === b.day
  );
}

let currentState: SiteStatsState = { status: "loading", data: null };
let inFlight: Promise<void> | null = null;
let lastFetchAt = 0;
const listeners = new Set<(state: SiteStatsState) => void>();

function emit(next: SiteStatsState) {
  currentState = next;
  listeners.forEach((fn) => fn(next));
}

function fetchStats(force = false) {
  if (typeof window === "undefined") return;
  if (document.visibilityState === "hidden" || navigator.onLine === false) return;
  if (inFlight) return;
  if (!force && lastFetchAt > 0 && Date.now() - lastFetchAt < REFRESH_MS) return;
  lastFetchAt = Date.now();
  inFlight = getSiteStats()
    .then((raw) => {
      const parsed = parseSiteStats(raw);
      if (!parsed) {
        if (currentState.status !== "ready") emit({ status: "error", data: null });
        return;
      }
      if (currentState.status === "ready" && sameStats(currentState.data, parsed)) return;
      emit({ status: "ready", data: parsed });
    })
    .catch(() => {
      // Keep previously loaded counts visible on transient background refresh errors.
      if (currentState.status !== "ready") emit({ status: "error", data: null });
    })
    .finally(() => {
      inFlight = null;
    });
}

let refCount = 0;
let timer = 0;

function onSoftRefresh() {
  fetchStats(false);
}

function onForceRefresh() {
  fetchStats(true);
}

function attachSharedPolling() {
  refCount++;
  if (refCount > 1 || typeof window === "undefined") return;
  timer = window.setInterval(onSoftRefresh, REFRESH_MS);
  window.addEventListener("history-updated", onForceRefresh);
  window.addEventListener("focus", onSoftRefresh);
  window.addEventListener("online", onForceRefresh);
  document.addEventListener("visibilitychange", onSoftRefresh);
}

function detachSharedPolling() {
  refCount = Math.max(0, refCount - 1);
  if (refCount > 0 || typeof window === "undefined") return;
  if (timer) {
    window.clearInterval(timer);
    timer = 0;
  }
  window.removeEventListener("history-updated", onForceRefresh);
  window.removeEventListener("focus", onSoftRefresh);
  window.removeEventListener("online", onForceRefresh);
  document.removeEventListener("visibilitychange", onSoftRefresh);
}

export function useSiteStats(initial?: SiteStats): SiteStatsState {
  const [state, setState] = useState<SiteStatsState>(() =>
    initial ? { status: "ready", data: initial } : currentState,
  );

  useEffect(() => {
    if (initial) return;
    listeners.add(setState);
    setState(currentState);
    attachSharedPolling();
    fetchStats(currentState.status !== "ready");
    return () => {
      listeners.delete(setState);
      detachSharedPolling();
    };
  }, [initial]);

  return state;
}
