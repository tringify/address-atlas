"""Work out which provinces each postal code belongs to.

Reads the pinned downloads listed in sources/postal-provinces/pins.json,
Google's patterns in sources/google-live/snapshot.json and the decisions in
curated/postal-provinces.json, and writes sources/postal-provinces/ranges.tsv.
tools/build.py needs only that file, so a build never downloads anything.

Run: python3 tools/postal_provinces.py --raw DIR [--fetch] [--accept]

  --raw DIR   folder with the downloaded files, outside the repository
  --fetch     download the files that are missing in DIR
  --accept    pin the files as they are now. Publishers replace these files in
              place; without this, a file that differs from its pin is refused
"""
import argparse, collections, csv, datetime, hashlib, io, json, pathlib, re, sys, urllib.request, zipfile

ROOT = pathlib.Path(__file__).resolve().parents[1]
DIR = ROOT / "sources/postal-provinces"
ALPHABET = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
# GeoNames puts the province in the second level for these countries.
SECOND_LEVEL = {"ES", "IT", "PH"}
# For these first-level codes the province depends on the second level.
SPLIT = {("ID", "91"), ("ID", "94"), ("PE", "15")}
# Entries of Google's lists whose identifier is not the atlas code.
GOOGLE_NAMES = {("TW", "金門縣"): "TW-KIN", ("TW", "連江縣"): "TW-LIE",
                ("UA", "Автономна Республіка Крим"): "UA-43"}
# Google's Russian list also has these two, which the atlas lists under Ukraine.
GOOGLE_SKIP = {("RU", "Автономна Республіка Крим"), ("RU", "Севастополь")}
FIPS = dict(zip(
    "01 02 04 05 06 08 09 10 11 12 13 15 16 17 18 19 20 21 22 23 24 25 26 27 28 29 30 31 32 33 34 35 36 37 38 39 40 41 42 44 45 46 47 48 49 50 51 53 54 55 56 60 66 69 72 78".split(),
    "AL AK AZ AR CA CO CT DE DC FL GA HI ID IL IN IA KS KY LA ME MD MA MI MN MS MO MT NE NV NH NJ NM NY NC ND OH OK OR PA RI SC SD TN TX UT VT VA WA WV WI WY AS GU MP PR VI".split()))


def load(p): return json.loads((ROOT / p).read_text())


def compact(code): return re.sub(r"[ \-]", "", code)


def fetch(raw, get, accept):
    pins = json.loads((DIR / "pins.json").read_text())
    for name, pin in pins.items():
        p = raw / name
        if not p.exists():
            if not get:
                sys.exit(f"{p} is missing; run with --fetch")
            req = urllib.request.Request(pin["url"], headers={"User-Agent": "address-atlas-tools"})
            with urllib.request.urlopen(req, timeout=300) as r:
                p.write_bytes(r.read())
        got = hashlib.sha256(p.read_bytes()).hexdigest()
        if got != pin["sha256"]:
            if not accept:
                sys.exit(f"{name}: sha256 is {got}, pinned {pin['sha256']}")
            pin["sha256"], pin["date"] = got, datetime.date.today().isoformat()
    (DIR / "pins.json").write_text(json.dumps(pins, indent=1) + "\n")


def geonames(raw):
    """country -> code -> Counter of provinces, through the explicit admin table."""
    table = {}
    for line in (DIR / "geonames-admin.tsv").read_text().splitlines():
        if line.startswith("#"): continue
        cc, code, name, iso = line.split("\t")[:4]
        table[cc, code] = (name, [] if iso == "-" else iso.split())
    countries = {cc for cc, _ in table}
    out = {cc: collections.defaultdict(collections.Counter) for cc in countries}
    names, unknown = collections.defaultdict(collections.Counter), set()
    with zipfile.ZipFile(raw / "geonames-allCountries.zip").open("allCountries.txt") as f:
        for line in io.TextIOWrapper(f, encoding="utf8"):
            r = line.rstrip("\n").split("\t")
            cc = r[0]
            if cc not in countries: continue
            if cc in SECOND_LEVEL: k, n = r[6], r[5]
            elif (cc, r[4]) in SPLIT: k, n = r[4] + "/" + r[6], r[5]
            else: k, n = r[4], r[3]
            names[cc, k][n] += 1
            if (cc, k) not in table:
                unknown.add((cc, k, n)); continue
            for iso in table[cc, k][1]:
                out[cc][compact(r[1])][iso] += 1
    for key, (name, _) in table.items():
        if key not in names: unknown.add((*key, "no longer in GeoNames"))
        elif names[key].most_common(1)[0][0] != name: unknown.add((*key, f"was {name}, is {names[key].most_common(1)[0][0]}"))
    if unknown:
        sys.exit(f"geonames-admin.tsv does not match GeoNames: {sorted(unknown)}")
    return out


def japanpost(raw):
    out = collections.defaultdict(collections.Counter)
    with zipfile.ZipFile(raw / "japanpost-utf_ken_all.zip").open("utf_ken_all.csv") as f:
        for r in csv.reader(io.TextIOWrapper(f, encoding="utf-8-sig")):
            out[r[2]]["JP-" + r[0][:2]] += 1
    return out


def census(raw):
    out = collections.defaultdict(collections.Counter)
    for r in csv.DictReader(io.StringIO((raw / "census-zcta-county.txt").read_text("utf-8-sig")), delimiter="|"):
        if r["GEOID_ZCTA5_20"] and int(r["AREALAND_PART"]):
            out[r["GEOID_ZCTA5_20"]]["US-" + FIPS[r["GEOID_COUNTY_20"][:2]]] += int(r["AREALAND_PART"])
    return out


def google(cc, provinces, aliases):
    s = load("sources/google-live/snapshot.json")["countries"][cc]
    keys, zips = s["sub_keys"].split("~"), s["sub_zips"].split("~")
    ids = (s.get("sub_isoids") or "~" * (len(keys) - 1)).split("~")
    out = []
    for key, iso, pattern in zip(keys, ids, zips):
        if not pattern or (cc, key) in GOOGLE_SKIP: continue
        found = [c for c in (aliases.get(f"{cc}-{x}", f"{cc}-{x}") for x in (iso, key) if x) if c in provinces]
        code = found[0] if found else GOOGLE_NAMES.get((cc, key))
        if not code:
            sys.exit(f"{cc}: Google's {key} has no atlas code")
        out.append((re.compile(pattern.replace(r"\d{2}", "").rstrip()), code))
    return out


def rules(d): return [(re.compile(k), v.split()) for k, v in (d or {}).items()]


def resolve(cc, cfg, sources, provinces, aliases):
    """Returns a function from a full key to its provinces, most likely first."""
    n = cfg["key"]
    evidence = {}
    for name in {s for layer in cfg["layers"] for s in layer} & set(sources):
        src = sources[name][cc] if name == "geonames" else sources[name]
        # Rows are cut to the key, and kept per prefix for codes no source lists.
        by = collections.defaultdict(collections.Counter)
        for code, c in src.items():
            if any(re.match(k, code) for k in cfg.get("ignore", {})): continue
            for i in range(1, n + 1): by[code[:i]].update(c)
        evidence[name] = by
    pats = google(cc, provinces, aliases) if any("google" in l for l in cfg["layers"]) else []
    own, forced, more = rules(cfg.get("rules")), rules(cfg.get("set")), rules(cfg.get("add"))

    def first(rs, key):
        return [c for r, v in rs if r.match(key) for c in v]

    def ask(name, key):
        if name == "google": return [c for r, c in pats if r.match(key)]
        if name == "rules": return first(own, key)
        if name.startswith("fill:"):
            for i in range(n - 1, int(name[5:]) - 1, -1):
                both = collections.Counter()
                for by in evidence.values(): both.update(by.get(key[:i], {}))
                if both: return ordered(both)
            return []
        return ordered(evidence[name].get(key, {}))

    def ordered(c): return [k for k, _ in sorted(c.items(), key=lambda x: -x[1])]  # ties keep the source's order

    def answer(key):
        got = first(forced, key)
        if not got:
            for layer in cfg["layers"]:
                got = [c for name in layer for c in ask(name, key)]
                if got: break
            got += first(more, key)
        return tuple(dict.fromkeys(got))
    return answer


def keys(cc, n):
    """Every key of a country in order."""
    if cc == "CA": alphabets = [ALPHABET[10:], ALPHABET[:10], ALPHABET[10:]]
    elif cc == "AR": alphabets = [ALPHABET[10:]]
    elif cc == "SO": alphabets = [ALPHABET[10:]] * 2
    elif cc == "KN": alphabets = ["K", "N", ALPHABET[:10], ALPHABET[:10]]
    elif cc == "KY": alphabets = ["K", "Y", ALPHABET[:10]]
    else: alphabets = [ALPHABET[:10]] * n
    out = [""]
    for a in alphabets: out = [p + c for p in out for c in a]
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--raw", required=True, type=pathlib.Path)
    ap.add_argument("--fetch", action="store_true")
    ap.add_argument("--accept", action="store_true")
    a = ap.parse_args()
    fetch(a.raw, a.fetch, a.accept)
    provinces = load("data/provinces.json")
    aliases = {x: c for c, p in provinces.items() for x in p["aliases"]}
    sources = {"geonames": geonames(a.raw), "japanpost": japanpost(a.raw), "census": census(a.raw)}
    lines, wrong = [], []
    for cc, cfg in sorted(load("curated/postal-provinces.json").items()):
        n, answer = cfg["key"], resolve(cc, cfg, sources, provinces, aliases)
        cache, start, last, prev, count = {}, None, (), None, 0
        for key in keys(cc, n):
            cache[key] = got = answer(key)
            if got != last:
                if last: lines.append((cc, start, prev, " ".join(last))); count += 1
                start, last = key, got
            prev = key
        if last: lines.append((cc, start, prev, " ".join(last))); count += 1
        used = {c for got in cache.values() for c in got}
        for c in sorted(used):
            if provinces.get(c, {}).get("country") != cc: sys.exit(f"{cc}: {c} is not one of its provinces")
        # Every GeoNames row must be inside the answer, or be listed as ignored.
        checked = 0
        for code, c in sources["geonames"].get(cc, {}).items():
            if any(re.match(k, code) for k in cfg.get("ignore", {})): continue
            checked += 1
            if set(c) - set(cache[code[:n]]):
                wrong.append(f"{cc} {code}: GeoNames {sorted(c)}, answer {cache[code[:n]]}")
        missing = [c for c, p in provinces.items() if p["country"] == cc and c not in used]
        print(f"{cc}: {count} ranges, {checked} GeoNames codes agree" + (f", never named: {' '.join(missing)}" if missing else ""))
    if wrong:
        print("\n".join(wrong)); sys.exit(f"{len(wrong)} GeoNames codes disagree with the answer")
    (DIR / "ranges.tsv").write_text("# country\tfirst\tlast\tprovinces, most likely first\n" + "".join("\t".join(l) + "\n" for l in lines))


if __name__ == "__main__":
    main()
