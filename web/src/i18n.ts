import i18n, {
  type BackendModule,
  type LanguageDetectorModule,
  type ParseKeys,
} from "i18next";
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
      .catch(() => localeLoaders[language === "zh-CN" ? "en-US" : "zh-CN"]())
      .then((mod) => callback(null, mod.default))
      .catch((err) => callback(err as Error, null));
  },
};

const rawDetector = new Detector();
const localeDetector: LanguageDetectorModule = {
  type: "languageDetector",
  init(services, detectorOptions) {
    rawDetector.init(services, detectorOptions);
  },
  detect() {
    const detected = rawDetector.detect();
    const candidates = Array.isArray(detected)
      ? detected
      : detected
        ? [detected]
        : [];
    for (const item of candidates) {
      const lower = item.toLowerCase();
      if (lower.startsWith("en")) return "en-US";
      if (lower.startsWith("zh")) return "zh-CN";
    }
    return "zh-CN";
  },
  cacheUserLanguage(lng) {
    rawDetector.cacheUserLanguage(lng);
  },
};

i18n.on("languageChanged", (lng) => {
  document.documentElement.lang = lng;
});

export const i18nReady = i18n
  .use(localeBackend)
  .use(localeDetector)
  .use(initReactI18next)
  .init({
    supportedLngs: Object.keys(localeLoaders),
    fallbackLng: false,
    load: "currentOnly",
    interpolation: { escapeValue: false },
    detection: {
      order: ["localStorage", "navigator"],
      caches: ["localStorage"],
    },
  });

export default i18n;
