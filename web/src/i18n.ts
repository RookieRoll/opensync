import { useSyncExternalStore } from "react";

import zhCN from "@/locales/zh-CN.yaml";
import en from "@/locales/en.yaml";

export type Locale = "zh-CN" | "en";

export const LANGS: Record<Locale, { label: string; value: Record<string, any> }> = {
  "zh-CN": { label: "简体中文", value: zhCN },
  en: { label: "English", value: en },
};

const LANG_STORAGE_KEY = "lang";

export function normalizeLocale(value: unknown): Locale | null {
  return value === "zh-CN" || value === "en" ? value : null;
}

function readStoredLocale(): Locale | null {
  try {
    return normalizeLocale(localStorage.getItem(LANG_STORAGE_KEY));
  } catch {
    return null;
  }
}

let currentLocale: Locale = readStoredLocale() ?? "zh-CN";
const listeners = new Set<() => void>();

export function getLocale(): Locale {
  return currentLocale;
}

export function setLocale(next: Locale) {
  currentLocale = next;
  // The frozen app stored the display language under the same plain key.
  try {
    localStorage.setItem(LANG_STORAGE_KEY, next);
  } catch {
    /* storage disabled: the in-memory locale still applies */
  }
  document.documentElement.lang = next;
  document.title = translate("title");
  listeners.forEach((listener) => listener());
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}

function lookup(dict: Record<string, any>, key: string): unknown {
  return key.split(".").reduce<any>((node, part) => (node == null ? undefined : node[part]), dict);
}

function interpolate(template: string, params?: Record<string, unknown>) {
  if (!params) {
    return template;
  }
  return template.replace(/\{(\w+)\}/g, (match, name) =>
    Object.prototype.hasOwnProperty.call(params, name) ? String(params[name]) : match
  );
}

export function translate(key: string, params?: Record<string, unknown>): string {
  const value = lookup(LANGS[currentLocale].value, key) ?? lookup(LANGS["zh-CN"].value, key);
  if (typeof value === "string") {
    const forms = params?.count != null ? value.split(" | ") : [value];
    return interpolate(forms.length === 2 ? forms[Number(params?.count) === 1 ? 0 : 1] : value, params);
  }
  if (typeof value === "number" || typeof value === "boolean") {
    return String(value);
  }
  return key;
}

/** Module-level translator for non-component code; re-reads the active locale. */
export const t = translate;

/** Re-renders the component whenever the display language changes. */
export function useLocale(): Locale {
  return useSyncExternalStore(subscribe, getLocale, getLocale);
}

export function useT() {
  useLocale();
  return translate;
}
