import { useLayoutEffect, useState } from "react";

const media = matchMedia("(prefers-color-scheme: dark)");
const defaults = new Map<symbol, string>();

function isDarkTheme(defaultTheme?: string) {
  const saved = localStorage.getItem("theme");
  if (saved === "light") return false;
  if (saved === "dark") return true;
  if (defaultTheme === "light") return false;
  if (defaultTheme === "dark") return true;
  // Default to dark theme unless the user explicitly switches to light.
  return true;
}

function applyTheme(defaultTheme?: string) {
  const dark = isDarkTheme(defaultTheme);
  document.documentElement.classList.toggle("dark", dark);
  return dark;
}

export function toggleThemePreference(currentDark: boolean) {
  localStorage.setItem("theme", currentDark ? "light" : "dark");
  applyTheme();
}

export function useResolvedDarkTheme(defaultTheme?: string) {
  const [dark, setDark] = useState(() => isDarkTheme(defaultTheme));
  useLayoutEffect(() => {
    const id = Symbol();
    if (defaultTheme) defaults.set(id, defaultTheme);
    const resolve = () => setDark(applyTheme(defaults.values().next().value));
    const storage = (event: StorageEvent) => {
      if (event.key === "theme" || event.key === null) resolve();
    };
    const html = document.documentElement;
    const observer = new MutationObserver(() =>
      setDark(html.classList.contains("dark")),
    );
    observer.observe(html, { attributes: true, attributeFilter: ["class"] });
    resolve();
    window.addEventListener("storage", storage);
    media.addEventListener("change", resolve);
    return () => {
      observer.disconnect();
      window.removeEventListener("storage", storage);
      media.removeEventListener("change", resolve);
      if (defaults.delete(id)) applyTheme(defaults.values().next().value);
    };
  }, [defaultTheme]);
  return dark;
}
