#!/usr/bin/env python3
"""Generate the open-source licences list shown in Settings -> About (views.md "About").

Usage: gen-licenses.py --android <aboutlibraries.json> --out <most-licenses.json.gz>

Sources, none maintained by hand except the last:
  - Go: `go list -deps` over ./libmost for android/arm64 with the build tags of build-core-android.sh,
    so only modules actually linked into libmost.so are listed, each with its own licence files from
    the module cache; plus the Go standard library and runtime.
  - Rust: the crates of libsignal-ffi, from libsignal's own acknowledgments (cargo-about output) in
    the libsignal source build-libsignal.sh unpacks.
  - Android: the AboutLibraries Gradle plugin's export of the release runtime classpath.
  - deliverable/licenses/extra.json: native code, C code embedded in Go modules, data and models.

Output: gzipped JSON {app, groups, components, texts}; components point into the deduplicated texts.
Called by the :android generateLicenses Gradle task before every build.
"""
import argparse
import gzip
import io
import json
import os
import re
import subprocess
import sys
import tarfile

ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
TP = os.path.join(ROOT, "build", "third_party")

GROUPS = [
    ("go", "Go modules in the core", "Compiled into libmost.so"),
    ("android", "Android and Kotlin libraries", "Compiled into the app"),
    ("native", "Native libraries", "C, C++ and Rust code in the app's native libraries"),
    ("rust", "Rust crates in libsignal-ffi", "From libsignal's acknowledgments"),
    ("data", "Data, models and artwork", "Bundled, or downloaded on the user's tap"),
]

warnings = []


def warn(msg):
    warnings.append(msg)
    print("gen-licenses: warning: " + msg, file=sys.stderr)


def norm(text):
    text = text.replace("\r\n", "\n").replace("\r", "\n")
    return "\n".join(line.rstrip() for line in text.split("\n")).strip("\n") + "\n"


def detect(text):
    """A best-effort SPDX id for a licence file's text."""
    t = " ".join(text.split())
    tl = t.lower()
    ids = []
    # The licences' own headings, not mentions: MPL-2.0 names the GPL family as secondary licences.
    if re.search(r"GNU AFFERO GENERAL PUBLIC LICENSE\s+Version 3", text):
        ids.append("AGPL-3.0")
    elif re.search(r"GNU LESSER GENERAL PUBLIC LICENSE\s+Version 3", text):
        ids.append("LGPL-3.0")
    elif re.search(r"GNU LESSER GENERAL PUBLIC LICENSE\s+Version 2.1", text):
        ids.append("LGPL-2.1")
    elif m := re.search(r"GNU GENERAL PUBLIC LICENSE\s+Version ([23])", text):
        ids.append("GPL-%s.0" % m.group(1))
    if "mozilla public license" in tl and ("version 2.0" in tl or "v. 2.0" in tl):
        ids.append("MPL-2.0")
    if "apache license" in tl and "version 2.0" in tl:
        ids.append("Apache-2.0")
    if "permission is hereby granted, free of charge" in tl:
        ids.append("MIT")
    if "redistribution and use in source and binary forms" in tl:
        if "neither the name" in tl or "names of its contributors may" in tl or "name of the copyright holder" in tl:
            ids.append("BSD-3-Clause")
        else:
            ids.append("BSD-2-Clause")
    if ("permission to use, copy, modify, and/or distribute this software" in tl
            or "permission to use, copy, modify, and distribute this software for any purpose" in tl) and not ids:
        ids.append("ISC")
    if "free and unencumbered software released into the public domain" in tl:
        ids.append("Unlicense")
    if "creative commons" in tl and "cc0" in tl:
        ids.append("CC0-1.0")
    if "boost software license" in tl:
        ids.append("BSL-1.0")
    if "zlib" in tl and "altered source versions must be plainly marked" in tl:
        ids.append("Zlib")
    if "unicode" in tl and "data files" in tl and "permission is hereby granted" in tl:
        ids = [i for i in ids if i != "MIT"] + ["Unicode-3.0"]
    seen = []
    for i in ids:
        if i not in seen:
            seen.append(i)
    return " AND ".join(seen)


class Texts:
    def __init__(self):
        self.items = []
        self.index = {}

    def add(self, text):
        text = norm(text)
        if text not in self.index:
            self.index[text] = len(self.items)
            self.items.append(text)
        return self.index[text]


def run(cmd, cwd=None, env=None):
    return subprocess.run(cmd, cwd=cwd, env=env, check=True, capture_output=True, text=True).stdout


# ---- Go ----

def go_modules(fdroid):
    env = dict(os.environ, GOOS="android", GOARCH="arm64", CGO_ENABLED="1")
    tags = "goolm,sqlite_fts5,no_line" if fdroid else "goolm,sqlite_fts5"
    flags = ["-mod=readonly"] if fdroid else []
    out = run(["go", "list", *flags, "-deps", "-json=ImportPath,Standard,Module", "-tags", tags, "./libmost"],
              cwd=os.path.join(ROOT, "core"), env=env)
    dec = json.JSONDecoder()
    pos, mods = 0, {}
    while True:
        while pos < len(out) and out[pos].isspace():
            pos += 1
        if pos >= len(out):
            break
        obj, pos = dec.raw_decode(out, pos)
        if obj.get("Standard"):
            continue
        m = obj.get("Module")
        if not m or m.get("Main"):
            continue
        mods[m["Path"]] = m
    goroot = run(["go", "env", "GOROOT"]).strip()
    goversion = run(["go", "env", "GOVERSION"]).strip()
    return mods, goroot, goversion


def deps_lock_repos():
    repos = {}
    for line in open(os.path.join(ROOT, "deps.lock"), encoding="utf-8"):
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        parts = line.split()
        if "=>" in parts:
            i = parts.index("=>")
            parts = parts[i + 1:]
        if len(parts) >= 4 and parts[-1].startswith("https://"):
            repos[parts[0]] = parts[-1]
    return repos


def go_url(path, repos):
    if path in repos:
        return repos[path]
    p = re.sub(r"/v\d+$", "", path)
    if p.startswith("github.com/"):
        return "https://" + "/".join(p.split("/")[:3])
    if p.startswith("golang.org/x/"):
        return "https://go.googlesource.com/" + p.split("/")[2]
    return "https://pkg.go.dev/" + path


LICENSE_FILE = re.compile(r"(?i)^(licen[cs]e|copying|unlicense|notice|patents)([.-].*)?$")


def license_files(d):
    try:
        names = sorted(os.listdir(d), key=lambda n: (not re.match(r"(?i)^licen", n), n.lower()))
    except OSError:
        return []
    out = []
    for n in names:
        if LICENSE_FILE.match(n) and not n.endswith(".go") and os.path.isfile(os.path.join(d, n)):
            out.append(os.path.join(d, n))
    return out


# ---- Text sources of extra.json ----

class Sources:
    def __init__(self, gomods):
        self.gomods = gomods

    def go_dir(self, module):
        m = self.gomods.get(module)
        if not m:
            return None
        r = m.get("Replace") or m
        return r.get("Dir")

    def read_one(self, spec):
        spec = spec.strip()
        if spec.startswith("go:"):
            rest = spec[3:]
            for module in sorted(self.gomods, key=len, reverse=True):
                if rest.startswith(module + "/"):
                    d = self.go_dir(module)
                    p = d and os.path.join(d, rest[len(module) + 1:])
                    return open(p, encoding="utf-8", errors="replace").read() if p and os.path.isfile(p) else None
            return None
        if spec.startswith("tp:"):
            p = os.path.join(TP, spec[3:])
            return open(p, encoding="utf-8", errors="replace").read() if os.path.isfile(p) else None
        if spec.startswith("tar:"):
            archive, member = spec[4:].split("!", 1)
            p = os.path.join(TP, archive)
            if not os.path.isfile(p):
                return None
            with tarfile.open(p) as tf:
                try:
                    f = tf.extractfile(member)
                except KeyError:
                    return None
                return f.read().decode("utf-8", "replace") if f else None
        p = os.path.join(ROOT, spec)
        return open(p, encoding="utf-8", errors="replace").read() if os.path.isfile(p) else None

    def read(self, spec):
        for alt in spec.split(" | "):
            t = self.read_one(alt)
            if t is not None:
                return t
        return None

    def version(self, v):
        if v.startswith("go:"):
            m = self.gomods.get(v[3:])
            return m and (m.get("Replace") or m).get("Version")
        if v.startswith("go-re:"):
            loc, pattern = v[6:].split("!", 1)
            t = self.read("go:" + loc)
            mm = t and re.search(pattern, t)
            return mm.group(1) if mm else None
        return v


# ---- Rust (libsignal acknowledgments) ----

def rust_crates(texts, sources):
    md = sources.read("tp:libsignal-0.106.1/acknowledgments/acknowledgments-android.md"
                      " | tar:dl/libsignal-v0.106.1.tar.gz!libsignal-0.106.1/acknowledgments/acknowledgments-android.md")
    if md is None:
        warn("libsignal acknowledgments not found (run scripts/build-libsignal.sh); Rust crates not listed")
        return []
    comps = []
    for m in re.finditer(r"^## (.+?)\n+```\n(.*?)\n```", md, re.S | re.M):
        header, text = m.group(1), m.group(2)
        lic = detect(text) or "See licence text"
        ti = texts.add(text)
        for crate in header.split(", "):
            name, _, version = crate.strip().rpartition(" ")
            if not name:
                name, version = version, ""
            comps.append({"g": "rust", "n": name, "v": version, "l": lic,
                          "u": "https://crates.io/crates/%s/%s" % (name, version) if version else "https://crates.io/crates/" + name,
                          "t": [ti]})
    if not comps:
        warn("no crates parsed from libsignal's acknowledgments")
    return comps


# ---- Android (AboutLibraries) ----

def android_libs(path, texts, sources):
    data = json.load(open(path, encoding="utf-8"))
    lics = data.get("licenses", {})
    comps = []
    for lib in data.get("libraries", []):
        uid = lib.get("uniqueId", "")
        ids = lib.get("licenses", [])
        names, tis = [], []
        for lid in ids:
            info = lics.get(lid, {})
            spdx = info.get("spdxId") or ""
            names.append(spdx or info.get("name") or lid)
            content = info.get("content")
            if not content and spdx:
                content = sources.read("licenses/texts/%s.txt" % spdx)
            if not content and (info.get("name") or "").startswith("ML Kit Terms"):
                content = sources.read("licenses/texts/ML-Kit-terms.txt")
            if not content:
                content = "%s\n\n%s\n" % (info.get("name") or lid, info.get("url") or "")
                if not info.get("url"):
                    warn("no licence text for %s (%s)" % (uid, lid))
            tis.append(texts.add(content))
        if not ids:
            warn("no licence for Android library " + uid)
        url = lib.get("website") or (lib.get("scm") or {}).get("url") or ""
        if not url:
            g, _, a = uid.partition(":")
            url = "https://mvnrepository.com/artifact/%s/%s" % (g, a)
        name = lib.get("name") or uid
        if name in ("${project.artifactId}", ""):
            name = uid
        comps.append({"g": "android", "n": name, "v": lib.get("artifactVersion", ""),
                      "l": " OR ".join(names) if names else "Unknown", "u": url, "t": tis})
    return comps


NOTICE_MARK = "name, version, licence, link.\n"


def update_notice(path, comps):
    """Rewrites NOTICE's generated component list when it changed."""
    old = open(path, encoding="utf-8").read()
    i = old.find(NOTICE_MARK)
    if i < 0:
        warn("NOTICE has no component list marker; not updated")
        return
    lines = []
    for g, title, _ in GROUPS:
        rows = [c for c in comps if c["g"] == g]
        if not rows:
            continue
        lines += ["", "%s (%d)" % (title, len(rows))]
        for c in rows:
            lines.append("- " + ", ".join(x for x in (c["n"], c["v"], c["l"], c["u"]) if x))
    new = old[:i + len(NOTICE_MARK)] + "\n".join(lines) + "\n"
    if new != old:
        with open(path, "w", encoding="utf-8") as f:
            f.write(new)
        print("gen-licenses: updated " + path)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--android", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--notice", help="NOTICE file whose component list to keep current")
    ap.add_argument("--fdroid", action="store_true", help="Use the F-Droid native graph and shipped assets")
    args = ap.parse_args()

    texts = Texts()
    extra = json.load(open(os.path.join(ROOT, "licenses", "extra.json"), encoding="utf-8"))
    mods, goroot, goversion = go_modules(args.fdroid)
    sources = Sources(mods)
    repos = deps_lock_repos()
    overrides = extra.get("go_overrides", {})
    comps = []

    # Go.
    std = [f for f in (os.path.join(goroot, "LICENSE"), os.path.join(goroot, "PATENTS")) if os.path.isfile(f)]
    comps.append({"g": "go", "n": "Go standard library and runtime", "v": goversion.removeprefix("go"),
                  "l": "BSD-3-Clause", "u": "https://go.dev",
                  "t": [texts.add(open(f, encoding="utf-8").read()) for f in std]})
    for path, m in sorted(mods.items(), key=lambda kv: kv[0].lower()):
        r = m.get("Replace") or m
        version = r.get("Version") or m.get("Version") or ""
        shown = path if not m.get("Replace") else "%s (%s)" % (path, r["Path"])
        ov = overrides.get(path)
        c = {"g": "go", "n": shown, "v": version, "u": go_url(r["Path"], repos)}
        if ov:
            c["l"] = ov["license"]
            c["note"] = ov.get("note", "")
            c["t"] = []
            for s in ov.get("texts", []):
                t = sources.read(s)
                if t is None:
                    warn("missing text %s for %s" % (s, path))
                else:
                    c["t"].append(texts.add(t))
        else:
            files = license_files(r.get("Dir") or "")
            if not files:
                warn("no licence file in Go module %s %s" % (path, version))
                c["l"] = "Unknown"
                c["t"] = []
            else:
                body = [open(f, encoding="utf-8", errors="replace").read() for f in files]
                main_ids = [detect(b) for b, f in zip(body, files) if re.match(r"(?i)^(licen|copying|unlicense)", os.path.basename(f))]
                lic = " AND ".join(dict.fromkeys(i for i in main_ids if i)) or "See licence text"
                if lic == "See licence text":
                    warn("unrecognised licence in Go module " + path)
                c["l"] = lic
                c["t"] = [texts.add(b) for b in body]
        comps.append(c)

    # Rust, Android, extra.
    comps.extend(rust_crates(texts, sources))
    comps.extend(android_libs(args.android, texts, sources))
    for e in extra["components"]:
        if args.fdroid and e.get("standard_only"):
            continue
        tis = []
        for s in e.get("texts", []):
            t = sources.read(s)
            if t is None:
                warn("missing text %s for %s" % (s, e["name"]))
                continue
            tis.append(texts.add(t))
        version = sources.version(e.get("version", "")) or ""
        if not version:
            warn("no version for " + e["name"])
        c = {"g": e["group"], "n": e["name"], "v": version, "l": e["license"], "u": e.get("url", ""), "t": tis}
        if e.get("note"):
            c["note"] = e["note"]
        comps.append(c)

    order = {g[0]: i for i, g in enumerate(GROUPS)}
    comps.sort(key=lambda c: (order[c["g"]], c["n"].lower(), c["v"]))
    agpl = open(os.path.join(ROOT, "LICENSE"), encoding="utf-8").read()
    doc = {
        "app": {"license": "GNU AGPL-3.0", "text": texts.add(agpl),
                "source": "https://github.com/muxmuxmux/mux/releases"},
        "groups": [{"id": g, "title": t, "summary": s} for g, t, s in GROUPS if any(c["g"] == g for c in comps)],
        "components": comps,
        "texts": texts.items,
    }
    raw = json.dumps(doc, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
    os.makedirs(os.path.dirname(os.path.abspath(args.out)), exist_ok=True)
    buf = io.BytesIO()
    with gzip.GzipFile(fileobj=buf, mode="wb", compresslevel=9, mtime=0) as gz:
        gz.write(raw)
    tmp = args.out + ".tmp"
    with open(tmp, "wb") as f:
        f.write(buf.getvalue())
    os.replace(tmp, args.out)
    counts = {g: sum(1 for c in comps if c["g"] == g) for g, _, _ in GROUPS}
    print("gen-licenses: %d components (%s), %d texts, %d bytes JSON, %d bytes gzipped -> %s" % (
        len(comps), ", ".join("%s %d" % kv for kv in counts.items()), len(texts.items), len(raw),
        len(buf.getvalue()), args.out))
    if args.notice:
        # A build without some source (no libsignal checkout, say) lists fewer components; it leaves
        # NOTICE as it is rather than drop them from it.
        if any("not found" in w or "missing" in w for w in warnings):
            print("gen-licenses: NOTICE not updated: sources are missing")
        else:
            update_notice(args.notice, comps)
    if warnings:
        print("gen-licenses: %d warnings" % len(warnings))


if __name__ == "__main__":
    main()
