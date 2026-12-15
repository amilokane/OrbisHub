import i18n, { type BackendModule, type ParseKeys } from "i18next";
import Detector from "i18next-browser-languagedetector";
import { initReactI18next } from "react-i18next";
import type en from "./locales/en-US.json";

export type Key = ParseKeys<"translation">;
type TranslationResource = typeof en;

declare module "i18next" {
  interface CustomTypeOptions {
    resources: { translation: TranslationResource };
  }
}

const localeLoaders: Record<
  string,
  () => Promise<{ default: TranslationResource }>
> = {
  "en-US": () => import("./locales/en-US.json"),
  "zh-CN": () => import("./locales/zh-CN.json"),
};

const localeBackend: BackendModule = {
  type: "backend",
  init() {},
  read(language, _namespace, callback) {
    const loader = localeLoaders[language] ?? localeLoaders["zh-CN"];
    loader()
      .then((mod) => callback(null, mod.default))
      .catch((err) => callback(err as Error, null));
  },
};

i18n.on("languageChanged", (lng) => {
  document.documentElement.lang = lng;
});

export const i18nReady = i18n
  .use(localeBackend)
  .use(Detector)
  .use(initReactI18next)
  .init({
    supportedLngs: Object.keys(localeLoaders),
    fallbackLng: "zh-CN",
    load: "currentOnly",
    interpolation: { escapeValue: false },
    detection: {
      order: ["localStorage", "navigator"],
      caches: ["localStorage"],
    },
  });

export default i18n;
