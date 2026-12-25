export type RegionDef = {
  code: string;
  zh: string;
  en: string;
  pattern: RegExp;
};

export const regions: RegionDef[] = [
  {
    code: "HK",
    zh: "香港",
    en: "Hong Kong",
    pattern: /🇭🇰|香港|hong\s*kong|\bhk\b|\bhkg\b/i,
  },
  {
    code: "TW",
    zh: "台湾",
    en: "Taiwan",
    pattern: /🇹🇼|台湾|台灣|台北|taiwan|taipei|\btw\b|\btpe\b/i,
  },
  {
    code: "JP",
    zh: "日本",
    en: "Japan",
    pattern: /🇯🇵|日本|东京|大阪|japan|tokyo|osaka|\bjp\b|\bnrt\b|\bkix\b/i,
  },
  {
    code: "SG",
    zh: "新加坡",
    en: "Singapore",
    pattern: /🇸🇬|新加坡|狮城|singapore|\bsg\b|\bsin\b/i,
  },
  {
    code: "KR",
    zh: "韩国",
    en: "Korea",
    pattern: /🇰🇷|韩国|首尔|korea|seoul|\bkr\b|\bicn\b/i,
  },
  {
    code: "US",
    zh: "美国",
    en: "United States",
    pattern:
      /🇺🇸|美国|洛杉矶|圣何塞|硅谷|西雅图|纽约|united\s*states|america|los\s*angeles|san\s*jose|seattle|dallas|chicago|\bus\b|\busa\b|\blax\b|\bsjc\b/i,
  },
  {
    code: "DE",
    zh: "德国",
    en: "Germany",
    pattern: /🇩🇪|德国|法兰克福|germany|frankfurt|\bde\b|\bfra\b/i,
  },
  {
    code: "GB",
    zh: "英国",
    en: "United Kingdom",
    pattern:
      /🇬🇧|英国|伦敦|united\s*kingdom|britain|london|\buk\b|\bgb\b|\blhr\b/i,
  },
  {
    code: "NL",
    zh: "荷兰",
    en: "Netherlands",
    pattern: /🇳🇱|荷兰|阿姆斯特丹|netherlands|amsterdam|\bnl\b|\bams\b/i,
  },
  {
    code: "FR",
    zh: "法国",
    en: "France",
    pattern: /🇫🇷|法国|巴黎|france|paris|\bfr\b|\bcdg\b/i,
  },
  {
    code: "CA",
    zh: "加拿大",
    en: "Canada",
    pattern: /🇨🇦|加拿大|多伦多|温哥华|canada|toronto|vancouver|\bca\b/i,
  },
  {
    code: "AU",
    zh: "澳大利亚",
    en: "Australia",
    pattern: /🇦🇺|澳大利亚|澳洲|悉尼|australia|sydney|\bau\b|\bsyd\b/i,
  },
];

export function classifyRegion(name: string, isZh: boolean) {
  for (const r of regions) {
    if (r.pattern.test(name)) {
      return {
        code: r.code,
        tile: r.code,
        label: isZh ? r.zh : r.en,
      };
    }
  }
  return {
    code: "OTHER",
    tile: "··",
    label: isZh ? "其他地区" : "Other Regions",
  };
}

const LEADING_FLAG_RE = /^(?:[\u{1F1E6}-\u{1F1FF}]{2}\s*)+/u;

export function stripLeadingFlag(name: string): string {
  const cleaned = name.trim().replace(LEADING_FLAG_RE, "").trim();
  return cleaned || name.trim();
}

export function splitHostDisplayName(name: string): {
  primary: string;
  secondary?: string;
} {
  const cleaned = stripLeadingFlag(name);
  const idx = cleaned.indexOf("·");
  if (idx > 0 && idx < cleaned.length - 1) {
    const primary = cleaned.slice(0, idx).trim();
    const secondary = cleaned.slice(idx + 1).trim();
    if (primary && secondary) {
      return { primary, secondary };
    }
  }
  return { primary: cleaned };
}

export function formatMultiplier(mult?: number): string | null {
  if (
    typeof mult !== "number" ||
    !Number.isFinite(mult) ||
    mult <= 0 ||
    Math.abs(mult - 1) < 1e-6
  ) {
    return null;
  }
  const rounded = Number(mult.toFixed(2));
  return `${rounded}x`;
}
