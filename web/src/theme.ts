import { useSyncExternalStore } from "react";

export type ColorScheme = "auto" | "light" | "dark";

// VueUse useDark() persisted "auto" | "light" | "dark" under this key; keep
// reading it so an upgrading user keeps the theme they chose.
const COLOR_SCHEME_STORAGE_KEY = "vueuse-color-scheme";

export function normalizeColorScheme(value: unknown): ColorScheme | null {
  return value === "auto" || value === "light" || value === "dark" ? value : null;
}

function readStoredScheme(): ColorScheme | null {
  try {
    return normalizeColorScheme(localStorage.getItem(COLOR_SCHEME_STORAGE_KEY));
  } catch {
    return null;
  }
}

const media = typeof window !== "undefined" ? window.matchMedia("(prefers-color-scheme: dark)") : null;
let currentScheme: ColorScheme = readStoredScheme() ?? "auto";
const listeners = new Set<() => void>();

export function getColorScheme(): ColorScheme {
  return currentScheme;
}

export function isDarkActive(scheme: ColorScheme = currentScheme) {
  if (scheme === "auto") {
    return media ? media.matches : false;
  }
  return scheme === "dark";
}

function applyTheme() {
  const dark = isDarkActive();
  document.documentElement.classList.toggle("dark", dark);
  document.documentElement.style.colorScheme = dark ? "dark" : "light";
}

export function setColorScheme(next: ColorScheme) {
  currentScheme = next;
  try {
    localStorage.setItem(COLOR_SCHEME_STORAGE_KEY, next);
  } catch {
    /* storage disabled: the in-memory scheme still applies */
  }
  applyTheme();
  listeners.forEach((listener) => listener());
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}

export function initTheme() {
  applyTheme();
  media?.addEventListener("change", () => {
    if (currentScheme === "auto") {
      applyTheme();
      listeners.forEach((listener) => listener());
    }
  });
}

export function useColorScheme() {
  const scheme = useSyncExternalStore(subscribe, getColorScheme, getColorScheme);
  return {
    scheme,
    isDark: isDarkActive(scheme),
    setScheme: setColorScheme,
    toggle: () => setColorScheme(isDarkActive() ? "light" : "dark"),
  };
}
