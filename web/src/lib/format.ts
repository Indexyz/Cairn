import { useMemo } from "react";
import { useTranslation } from "react-i18next";

export { LAYOUT_MODES, isValidLayoutMode } from "@/lib/format-shared";
export type { LayoutMode, LayoutMode as LayoutModeType } from "@/lib/format-shared";

function bcp47(locale: string | undefined): string | undefined {
  return locale ? locale.replace("_", "-") : undefined;
}

const timeFormatters = new Map<string, Intl.DateTimeFormat>();
const dateFormatters = new Map<string, Intl.DateTimeFormat>();
const shortTimeFormatters = new Map<string, Intl.DateTimeFormat>();

function getFormatter(
  cache: Map<string, Intl.DateTimeFormat>,
  locale: string | undefined,
  options: Intl.DateTimeFormatOptions,
): Intl.DateTimeFormat {
  const tag = bcp47(locale);
  const key = tag ?? "";
  let fmt = cache.get(key);
  if (!fmt) {
    fmt = new Intl.DateTimeFormat(tag, options);
    cache.set(key, fmt);
  }
  return fmt;
}

export function formatTime(ts: string | null | undefined, locale?: string): string {
  if (!ts) return "";
  return getFormatter(timeFormatters, locale, {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  }).format(new Date(ts));
}

export function formatDate(ts: string | null | undefined, locale?: string): string {
  if (!ts) return "";
  const date = new Date(ts);
  const datePart = getFormatter(dateFormatters, locale, {
    year: "numeric",
    month: "short",
    day: "numeric",
  }).format(date);
  const timePart = getFormatter(shortTimeFormatters, locale, {
    hour: "2-digit",
    minute: "2-digit",
  }).format(date);
  return `${datePart} ${timePart}`;
}

export function formatTimelineDate(ts: string | null | undefined, locale?: string): string {
  if (!ts) return "";
  return getFormatter(dateFormatters, locale, {
    year: "numeric",
    month: "short",
    day: "numeric",
  }).format(new Date(ts));
}

export function formatDurationMs(ms: number): string {
  const totalSeconds = Math.max(0, Math.round(ms / 1000));
  const hours = Math.floor(totalSeconds / 3600);
  const minutes = Math.floor((totalSeconds % 3600) / 60);
  const seconds = totalSeconds % 60;
  if (hours > 0) return `${hours}h ${minutes}m`;
  if (minutes > 0) return `${minutes}m ${seconds}s`;
  return `${seconds}s`;
}

export interface UseFormatResult {
  locale: string | undefined;
  time: (ts: string | null | undefined) => string;
  date: (ts: string | null | undefined) => string;
  timelineDate: (ts: string | null | undefined) => string;
  duration: (ms: number) => string;
}

export function useFormat(): UseFormatResult {
  const { i18n } = useTranslation();
  const locale = i18n.resolvedLanguage ?? i18n.language;
  return useMemo(
    () => ({
      locale,
      time: (ts: string | null | undefined) => formatTime(ts, locale),
      date: (ts: string | null | undefined) => formatDate(ts, locale),
      timelineDate: (ts: string | null | undefined) => formatTimelineDate(ts, locale),
      duration: formatDurationMs,
    }),
    [locale],
  );
}
