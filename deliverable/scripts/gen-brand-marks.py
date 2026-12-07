#!/usr/bin/env python3
"""Generates BrandMarks.kt, the networks' real one-colour marks (apps.md "Network marks"), from Simple
Icons SVG files, and OfficialMarks.kt, the official brand artwork the network icons use
(views.md "Network branding"), from the brands' own files. The versions and sources are pinned in
deliverable/deps.lock; download them into empty folders first:

    V=16.38.1; D=$(mktemp -d); O=$(mktemp -d)
    for s in whatsapp telegram messenger instagram googlemessages signal discord reddit x github gmail line matrix xmpp localsend googlechat steam googlephotos googlecalendar; do
      curl -sf -o "$D/$s.svg" "https://cdn.jsdelivr.net/npm/simple-icons@$V/icons/$s.svg"
    done
    curl -sf -o "$D/simple-icons.json" "https://cdn.jsdelivr.net/npm/simple-icons@$V/data/simple-icons.json"
    W=https://commons.wikimedia.org/wiki/Special:FilePath
    curl -sfL -o "$O/gmail.svg" "$W/Gmail_icon_(2020).svg"
    curl -sfL -o "$O/slack.svg" "$W/Slack_icon_2019.svg"
    curl -sfL -o "$O/googlemessages.svg" "$W/Google_Messages_icon_(2022).svg"
    curl -sfL -o "$O/messenger.svg" "$W/Facebook_Messenger_logo_2020.svg"
    curl -sfL -o "$O/linkedin.svg" "$W/LinkedIn_icon.svg"
    curl -sf -o "$O/telegram.svg" "https://telegram.org/img/t_logo.svg"
    curl -sfL -o "$O/quickshare.svg" "$W/Quickshare.svg"
    shasum -a 256 "$O"/*.svg   # compare with deps.lock
    python3 -I deliverable/scripts/gen-brand-marks.py "$D" "$V" "$O"

simple-icons.json carries each brand's official colour ("hex"), which the colour network icons use.
Then run gen-network-icons.py for the notification icons. Brands missing from Simple Icons (removed
at their owners' request, or never added) use official artwork where available and app glyphs otherwise.
"""
import json
import os
import re
import sys
import xml.etree.ElementTree as ET

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
OUT = os.path.join(ROOT, "app/shared/src/commonMain/kotlin/io/most/shared/BrandMarks.kt")
OFFICIAL_OUT = os.path.join(ROOT, "app/shared/src/commonMain/kotlin/io/most/shared/OfficialMarks.kt")

# Simple Icons slug -> Kotlin name.
MARKS = {
    "whatsapp": "WhatsApp",
    "telegram": "Telegram",
    "messenger": "Messenger",
    "instagram": "Instagram",
    "googlemessages": "GoogleMessages",
    "signal": "Signal",
    "discord": "Discord",
    "reddit": "Reddit",
    "x": "X",
    "github": "GitHub",
    "gmail": "Gmail",
    "line": "Line",
    "matrix": "Matrix",
    "xmpp": "XMPP",
    "localsend": "LocalSend",
    "googlechat": "GoogleChat",
    "steam": "Steam",
    "googlephotos": "GooglePhotos",
    "googlecalendar": "GoogleCalendar",
}
SVG = "{http://www.w3.org/2000/svg}"


ARGS = {"M": 2, "L": 2, "H": 1, "V": 1, "C": 6, "S": 4, "Q": 4, "T": 2, "A": 7, "Z": 0}
NUMBER = re.compile(r"[+-]?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?")


def normalize(d):
    """Rewrites SVG path data with every number and arc flag separated. Simple Icons writes arc flags
    run together ("a1 1 0 01.5.5"), which some Android path parsers misread."""
    out, i, cmd = [], 0, None
    while i < len(d):
        ch = d[i]
        if ch in " ,\t\n":
            i += 1
            continue
        if ch.upper() in ARGS:
            cmd = ch
            out.append(ch)
            i += 1
            if ch.upper() == "Z":
                cmd = None
            continue
        if cmd is None:
            sys.exit("path data has numbers without a command")
        n = ARGS[cmd.upper()]
        for k in range(n):
            while i < len(d) and d[i] in " ,\t\n":
                i += 1
            if cmd.upper() == "A" and k in (3, 4):
                if i >= len(d) or d[i] not in "01":
                    sys.exit("bad arc flag")
                out.append(d[i])
                i += 1
                continue
            m = NUMBER.match(d, i)
            if not m:
                sys.exit("bad number at %d" % i)
            out.append(m.group(0))
            i = m.end()
        # Further coordinates repeat the command (a moveto's become linetos).
        if cmd == "M":
            cmd = "L"
        elif cmd == "m":
            cmd = "l"
    return " ".join(out)


def read(folder, slug):
    path = os.path.join(folder, slug + ".svg")
    if not os.path.isfile(path):
        return None
    try:
        root = ET.parse(path).getroot()
    except ET.ParseError:
        return None  # a 404 page, not an icon
    paths = [p.get("d") for p in root.iter(SVG + "path")]
    title = next((t.text for t in root.iter(SVG + "title")), slug)
    if root.get("viewBox") != "0 0 24 24" or len(paths) != 1:
        sys.exit("%s: not a single-path 24x24 Simple Icons SVG" % slug)
    d = paths[0]
    if not re.fullmatch(r"[MmLlHhVvCcSsQqTtAaZz0-9.,\- e]+", d):
        sys.exit("%s: unexpected characters in the path" % slug)
    return title, normalize(d)


def colours(folder):
    """Each slug's official brand colour from Simple Icons' data file, as RRGGBB."""
    path = os.path.join(folder, "simple-icons.json")
    if not os.path.isfile(path):
        sys.exit("simple-icons.json is missing from the folder")
    with open(path) as f:
        data = json.load(f)
    icons = data if isinstance(data, list) else data.get("icons", [])
    out = {}
    for icon in icons:
        slug, hexval = icon.get("slug"), icon.get("hex", "")
        if slug in MARKS and re.fullmatch(r"[0-9A-Fa-f]{6}", hexval):
            out[slug] = hexval.upper()
    return out


# The official multi-colour marks (apps.md "Network marks"): slug -> (Kotlin name, source, which
# shapes to keep). "all" keeps the whole mark, which the colour icons draw on white; "white" keeps only
# the white shapes, which the colour icons draw on the brand's own colour or gradient (the dropped
# disc or square is the tile itself).
OFFICIAL = {
    "gmail": ("Gmail", "https://commons.wikimedia.org/wiki/File:Gmail_icon_(2020).svg", "all"),
    "slack": ("Slack", "https://commons.wikimedia.org/wiki/File:Slack_icon_2019.svg", "all"),
    "googlemessages": ("GoogleMessages", "https://commons.wikimedia.org/wiki/File:Google_Messages_icon_(2022).svg", "all"),
    "messenger": ("Messenger", "https://commons.wikimedia.org/wiki/File:Facebook_Messenger_logo_2020.svg", "all"),
    "telegram": ("TelegramPlane", "https://telegram.org/img/t_logo.svg", "white"),
    "linkedin": ("LinkedInLetters", "https://commons.wikimedia.org/wiki/File:LinkedIn_icon.svg", "white"),
}
# The same source geometry is used for the tintable Compose and Android marks.
MONOCHROME = {
    "linkedin": ("LinkedInMonochrome", OFFICIAL["linkedin"][1], "cutout"),
    "quickshare": ("QuickShare", "https://commons.wikimedia.org/wiki/File:Quickshare.svg", "symbol"),
}
HEX = re.compile(r"#([0-9A-Fa-f]{3}|[0-9A-Fa-f]{6})")


def tag(el):
    return el.tag.split("}")[-1]


def style_of(el, key):
    for part in (el.get("style") or "").split(";"):
        if ":" in part and part.split(":")[0].strip() == key:
            return part.split(":", 1)[1].strip()
    return el.get(key)


def rgb(text, slug):
    m = HEX.fullmatch(text.strip())
    if not m:
        sys.exit("%s: unsupported colour %r" % (slug, text))
    h = m.group(1)
    if len(h) == 3:
        h = "".join(c * 2 for c in h)
    return h.upper()


def num(text):
    return float(re.match(r"[+-]?[\d.]+(?:[eE][+-]?\d+)?", text.strip()).group(0))


def fmt(x):
    s = ("%.4f" % x).rstrip("0").rstrip(".")
    return (s if s not in ("", "-0") else "0") + "f"


def radial(el, slug):
    """A radialGradient as a Compose brush in the mark's own coordinates. Only a uniform scale (with
    any flip or rotation) is supported, which keeps the gradient circular."""
    if el.get("gradientUnits") != "userSpaceOnUse":
        sys.exit("%s: gradient not in user space" % slug)
    cx, cy, r = num(el.get("cx")), num(el.get("cy")), num(el.get("r"))
    a, b, c, d, e, f = 1, 0, 0, 1, 0, 0
    t = el.get("gradientTransform")
    if t:
        m = re.fullmatch(r"\s*matrix\(([^)]*)\)\s*", t)
        if not m:
            sys.exit("%s: unsupported gradientTransform" % slug)
        a, b, c, d, e, f = [float(v) for v in re.split(r"[\s,]+", m.group(1).strip())]
    det = abs(a * d - b * c)
    if abs(det - (a * a + b * b)) > 1e-6 * det or abs(a * c + b * d) > 1e-6 * det:
        sys.exit("%s: gradient is not circular" % slug)
    centre = (a * cx + c * cy + e, b * cx + d * cy + f)
    stops = []
    for s in el:
        if tag(s) == "stop":
            stops.append((num(s.get("offset")), rgb(style_of(s, "stop-color"), slug)))
    pairs = ", ".join("%s to Color(0xFF%s)" % (fmt(o), h) for o, h in stops)
    return "Brush.radialGradient(%s, center = Offset(%s, %s), radius = %s)" % (
        pairs, fmt(centre[0]), fmt(centre[1]), fmt(r * det ** 0.5))


def shapes(el, slug, gradients, fill="#000", rule="nonzero"):
    """Yields (path data, brush, is white, even-odd) for every filled shape, with fills inherited from
    groups. A shape filled with a gradient the file does not define as radial gets no brush."""
    fill = style_of(el, "fill") or fill
    rule = style_of(el, "fill-rule") or rule
    kind = tag(el)
    if kind in ("defs", "title", "linearGradient", "radialGradient", "desc", "metadata"):
        return
    d = None
    if kind == "path":
        d = el.get("d")
    elif kind == "circle":
        cx, cy, r = num(el.get("cx")), num(el.get("cy")), num(el.get("r"))
        d = "M %r %r a %r %r 0 1 0 %r 0 a %r %r 0 1 0 %r 0 z" % (cx - r, cy, r, r, 2 * r, r, r, -2 * r)
    if d is not None and fill != "none":
        m = re.fullmatch(r"url\(#([^)]+)\)", fill)
        if m:
            g = gradients.get(m.group(1))
            brush, white = (radial(g, slug) if g is not None else None), False
        else:
            h = rgb(fill, slug)
            brush, white = "SolidColor(Color(0xFF%s))" % h, h == "FFFFFF"
        yield normalize(d), brush, white, rule == "evenodd"
    for child in el:
        yield from shapes(child, slug, gradients, fill, rule)


def official(folder):
    lines = [
        "package io.most.shared",
        "",
        "import androidx.compose.ui.geometry.Offset",
        "import androidx.compose.ui.graphics.Brush",
        "import androidx.compose.ui.graphics.Color",
        "import androidx.compose.ui.graphics.PathFillType",
        "import androidx.compose.ui.graphics.SolidColor",
        "import androidx.compose.ui.graphics.vector.ImageVector",
        "import androidx.compose.ui.graphics.vector.addPathNodes",
        "import androidx.compose.ui.unit.dp",
        "",
        "// Generated by deliverable/scripts/gen-brand-marks.py from the brands' official logo files named",
        "// below and pinned in deliverable/deps.lock. Do not edit by hand. The marks are trademarks of their",
        "// owners and identify the networks only (apps.md \"Network marks\", deliverable/NOTICE).",
        "",
        "/** Official logo geometry for network icons (views.md \"Network branding\"). */",
        "object OfficialMarks {",
    ]
    for slug, (name, source, keep) in [*OFFICIAL.items(), *MONOCHROME.items()]:
        path = os.path.join(folder, slug + ".svg")
        if not os.path.isfile(path):
            sys.exit("%s.svg is missing from %s" % (slug, folder))
        root = ET.parse(path).getroot()
        if keep == "symbol":
            root = next(root.iter(SVG + "symbol"))
        if root.get("viewBox"):
            x0, y0, w, h = [float(v) for v in re.split(r"[\s,]+", root.get("viewBox").strip())]
        else:
            x0, y0, w, h = 0.0, 0.0, num(root.get("width")), num(root.get("height"))
        side = max(w, h)
        tx, ty = -x0 + (side - w) / 2, -y0 + (side - h) / 2
        gradients = {g.get("id"): g for g in root.iter(SVG + "radialGradient")}
        got = [s for s in shapes(root, slug, gradients) if s[1] is not None and (keep in ("all", "cutout") or s[2])]
        if keep == "cutout":
            got = [(" ".join(shape[0] for shape in got), "SolidColor(Color.Black)", False, True)]
        elif keep == "symbol":
            got = [(d, "SolidColor(Color.Black)", False, evenodd) for d, _, _, evenodd in got]
        if not got:
            sys.exit("%s: no shapes kept" % slug)
        lines.append("    /** %s, from %s. */" % (name, source))
        lines.append('    val %s: ImageVector = ImageVector.Builder(name = "%s", defaultWidth = 24.dp, defaultHeight = 24.dp,' % (name, slug))
        lines.append("        viewportWidth = %s, viewportHeight = %s)" % (fmt(side), fmt(side)))
        lines.append("        .addGroup(translationX = %s, translationY = %s)" % (fmt(tx), fmt(ty)))
        for d, brush, _, evenodd in got:
            rule = ", pathFillType = PathFillType.EvenOdd" if evenodd else ""
            lines.append('        .addPath(addPathNodes("%s"), fill = %s%s)' % (d, brush, rule))
        lines.append("        .clearGroup()")
        lines.append("        .build()")
    lines.append("}")
    with open(OFFICIAL_OUT, "w") as f:
        f.write("\n".join(lines) + "\n")
    print("wrote %d official marks to %s" % (len(OFFICIAL) + len(MONOCHROME), OFFICIAL_OUT))


def main():
    if len(sys.argv) != 4:
        sys.exit(__doc__)
    folder, version = sys.argv[1], sys.argv[2]
    official(sys.argv[3])
    found = {}
    for slug, name in MARKS.items():
        got = read(folder, slug)
        if got:
            found[slug] = (name,) + got
    hexes = colours(folder)
    for slug in found:
        if slug not in hexes:
            sys.exit("%s: no colour in simple-icons.json" % slug)
    missing = sorted(set(MARKS) - set(found))
    lines = [
        "package io.most.shared",
        "",
        "import androidx.compose.ui.graphics.Color",
        "import androidx.compose.ui.graphics.SolidColor",
        "import androidx.compose.ui.graphics.vector.ImageVector",
        "import androidx.compose.ui.graphics.vector.addPathNodes",
        "import androidx.compose.ui.unit.dp",
        "",
        "// Generated by deliverable/scripts/gen-brand-marks.py from Simple Icons %s (simpleicons.org," % version,
        "// CC0 1.0). Do not edit by hand. The marks are trademarks of their owners and identify the",
        "// networks only (apps.md \"Network marks\", deliverable/NOTICE).",
        "",
        "private fun mark(name: String, pathData: String): ImageVector =",
        "    ImageVector.Builder(name = name, defaultWidth = 24.dp, defaultHeight = 24.dp, viewportWidth = 24f, viewportHeight = 24f)",
        "        .addPath(pathData = addPathNodes(pathData), fill = SolidColor(Color.Black))",
        "        .build()",
        "",
        "/**",
        " * The real one-colour marks of the networks Simple Icons has, tinted by NetworkIcon, and each",
        " * brand's official colour (Simple Icons' \"hex\") for the colour network icons.",
        " */",
        "object BrandMarks {",
    ]
    for slug in MARKS:
        if slug not in found:
            continue
        name, title, d = found[slug]
        lines.append("    /** %s (Simple Icons \"%s\"). */" % (title, slug))
        lines.append('    val %s: ImageVector = mark("%s", "%s")' % (name, slug, d))
    lines.append("")
    lines.append("    /** Each mark's brand colour, by Simple Icons slug. */")
    lines.append("    val hex: Map<String, Color> = mapOf(")
    for slug in MARKS:
        if slug in found:
            lines.append('        "%s" to Color(0xFF%s),' % (slug, hexes[slug]))
    lines.append("    )")
    lines.append("}")
    with open(OUT, "w") as f:
        f.write("\n".join(lines) + "\n")
    print("wrote %d marks to %s" % (len(found), OUT))
    if missing:
        print("missing (use another source): " + ", ".join(missing))


main()
