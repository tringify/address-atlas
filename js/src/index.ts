import { countriesData, provincesData, languagesData, postalProvincesData } from "./data.js";

export interface PostalOp { char: string; after?: number; before_last?: number; only_when_length?: number[]; only_when_match?: string; unless_match?: string }
export interface Postal {
  kind: string; pattern: string; examples: string[]; required: boolean; uppercase: boolean; strip: string;
  insert: PostalOp[]; prefix: { text: string; required: boolean } | null;
  /** Letters people put before the code ("D-10115"), dropped from what is typed. Longest first. */
  typed_prefixes: string[];
  max_length: number; input_mode: "numeric" | "text";
}
export interface Country {
  layout: string[][]; envelope: string[]; envelope_latin: string[] | null; envelope_languages: string[];
  province_print: "code" | "name"; required: string[]; uppercase: string[];
  city_kind: string; district_kind: string | null;
  province: { kind: string; codes: string[] } | null; postal: Postal | null;
}
export interface ProvinceInfo { country: string; local: string; latin: string; aliases: string[] }
export interface Locale { labels: Record<string, string>; countries: Record<string, string>; provinces: Record<string, string> }
export interface Address {
  first_name?: string; last_name?: string; company?: string; address1?: string; address2?: string; district?: string;
  city?: string; province_code?: string; postal_code?: string; country_code: string; phone?: string;
}

const countries = countriesData as unknown as Record<string, Country>;
const provinces = provincesData as unknown as Record<string, ProvinceInfo>;
export const languages: readonly string[] = languagesData as string[];
const aliases: Record<string, string> = {};
for (const [code, p] of Object.entries(provinces)) for (const a of p.aliases) aliases[a] = code;

export class AtlasError extends Error {
  constructor(public code: "unknown_country" | "unknown_language" | "no_postal_code" | "postal_invalid") { super(code); }
}

export function countryCodes(): string[] { return Object.keys(countries).sort(); }

export function getCountry(code: string): Country {
  const c = countries[code.toUpperCase()];
  if (!c) throw new AtlasError("unknown_country");
  return c;
}

/** Resolves a retired province code to its successor. */
export function getProvince(code: string): { code: string; province: ProvinceInfo } | null {
  let c = code.toUpperCase();
  c = aliases[c] ?? c;
  const p = provinces[c];
  return p ? { code: c, province: p } : null;
}

const localeCache = new Map<string, Locale>();
/** Loads one language. Pass a loader that returns data/i18n/<lang>.json (e.g. dynamic import or fetch). */
export async function loadLocale(lang: string, loader: (lang: string) => Promise<Locale>): Promise<Locale> {
  if (!languages.includes(lang)) throw new AtlasError("unknown_language");
  let l = localeCache.get(lang);
  if (!l) { l = await loader(lang); localeCache.set(lang, l); }
  return l;
}

const DASHES = "‐‑‒–—―−﹣ーｰ";
const DROPPED = "〒〠〶\u200b\u200c\u200d\u200e\u200f\u2060\ufeff";
const SPACE = /[\t-\r\u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]/;

/** What was typed, reduced to the code's own characters in capitals. */
function compactPostal(p: Postal, input: string): string {
  let out = "";
  for (let ch of input) {
    if (ch >= "！" && ch <= "～") ch = String.fromCharCode(ch.charCodeAt(0) - 0xfee0); // full-width forms of ASCII
    else if (DASHES.includes(ch)) ch = "-";
    else if (DROPPED.includes(ch)) continue;
    else if (ch === "ı" || ch === "İ") ch = "I"; // i on a Turkish keyboard
    else if (SPACE.test(ch)) ch = " ";
    if (p.strip.includes(ch)) continue;
    out += ch >= "a" && ch <= "z" ? ch.toUpperCase() : ch;
  }
  return out;
}

/** Puts the country's separators into a compact code. */
function apply(p: Postal, s: string): string {
  let out = "", from = 0;
  // Operations are in order of position, so one pass writes the result.
  for (const op of p.insert) {
    if (op.only_when_length && !op.only_when_length.includes(s.length)) continue;
    if (op.only_when_match && !new RegExp(op.only_when_match).test(s)) continue;
    if (op.unless_match && new RegExp(op.unless_match).test(s)) continue;
    const at = op.before_last ? s.length - op.before_last : op.after ?? 0;
    if (at > from && at < s.length) { out += s.slice(from, at) + op.char; from = at; }
  }
  return out + s.slice(from);
}

const patterns = new Map<Postal, RegExp>();

/** The standard written form of a postal code, or null when it is not valid. */
function normalized(p: Postal, input: string): string | null {
  let re = patterns.get(p);
  if (!re) patterns.set(p, re = new RegExp(`^(?:${p.pattern})$`));
  const compact = compactPostal(p, input);
  const out = apply(p, compact);
  if (re.test(out)) return out;
  for (const pre of p.typed_prefixes) {
    if (compact.length > pre.length && compact.startsWith(pre)) {
      const got = apply(p, compact.slice(pre.length));
      if (re.test(got)) return got;
    }
  }
  return null;
}

/**
 * Returns the standard written form of a postal code, or throws AtlasError. It
 * also reads full-width characters ("１００－０００１"), the postal mark 〒 and a
 * country sign before the code ("D-10115").
 */
export function normalizePostal(countryCode: string, input: string): string {
  const p = getCountry(countryCode).postal;
  if (!p) throw new AtlasError("no_postal_code");
  const out = normalized(p, input);
  if (out === null) throw new AtlasError("postal_invalid");
  return out;
}

const postalProvinces = postalProvincesData as unknown as Record<string, { key: number; sets: string[]; starts: string }>;

/**
 * The ISO codes of the provinces a postal code can belong to, most likely
 * first. A code used on both sides of a border returns every province. `known`
 * is false when there is no data for the country or the code, and when the code
 * is not valid: say nothing about the province then.
 */
export function provincesForPostal(country: string, postal: string): { codes: string[]; known: boolean } {
  const cc = country.toUpperCase();
  const none = { codes: [], known: false };
  const pp = Object.hasOwn(postalProvinces, cc) ? postalProvinces[cc] : undefined;
  const code = pp ? normalized(countries[cc].postal!, postal) : null;
  if (!pp || code === null) return none;
  const key = code.replace(/[ -]/g, "").slice(0, pp.key), size = pp.key + 2;
  if (key.length < pp.key) return none;
  // Each record of starts is a range's first key and the number of its set.
  let lo = 0, hi = pp.starts.length / size;
  while (lo < hi) {
    const mid = (lo + hi) >> 1;
    if (pp.starts.slice(mid * size, mid * size + pp.key) > key) hi = mid; else lo = mid + 1;
  }
  const set = lo ? parseInt(pp.starts.slice(lo * size - 2, lo * size), 36) : 0;
  return set ? { codes: pp.sets[set - 1].split(" "), known: true } : none;
}

/** The countries provincesForPostal has data for, sorted. */
export function postalProvinceCountries(): string[] { return Object.keys(postalProvinces).sort(); }

/** Placeholder for a postal code input: the country's first example. */
export function postalPlaceholder(countryCode: string): string | null {
  return getCountry(countryCode).postal?.examples[0] ?? null;
}

/** Printed address lines in `lang` (the locale's language), in the country's order. */
export function formatAddress(a: Address, locale: Locale, lang: string): string[] {
  const c = getCountry(a.country_code);
  const code = (a.province_code ?? "").toUpperCase();
  const suffix = code.slice(code.indexOf("-") + 1);
  const province = !code ? "" : c.province_print === "code" && code.includes("-") && /^[A-Z]+$/.test(suffix) ? suffix : locale.provinces[code] ?? "";
  const vals: Record<string, string> = {
    first_name: a.first_name ?? "", last_name: a.last_name ?? "", company: a.company ?? "",
    address1: a.address1 ?? "", address2: a.address2 ?? "", district: a.district ?? "", city: a.city ?? "",
    province_code: province, postal_code: a.postal_code ?? "",
  };
  const envelope = c.envelope_latin && !c.envelope_languages.includes(lang.split("-")[0]) ? c.envelope_latin : c.envelope;
  const lines: string[] = [];
  for (const tpl of envelope) {
    const line = tpl.replace(/\{([a-z_0-9]+)\}/g, (_, f: string) => (c.uppercase.includes(f) ? vals[f].toUpperCase() : vals[f]))
      .split(/\s+/).filter(Boolean).join(" ").replace(/^[ ,-]+|[ ,-]+$/g, "");
    if (line) lines.push(line);
  }
  lines.push(locale.countries[a.country_code.toUpperCase()]);
  return lines;
}
