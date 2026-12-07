#!/usr/bin/env python3
"""Regenerate the macOS icon from the canonical mark and Android launcher artwork.

Requires macOS iconutil and rsvg-convert. Normal packaging uses the checked-in ICNS.
"""
import pathlib
import subprocess
import tempfile
import xml.etree.ElementTree as ET

root = pathlib.Path(__file__).resolve().parents[1]
brand = root / "brand"
drawable = root / "app/android/src/main/res/drawable"
android = "{http://schemas.android.com/apk/res/android}"
svg = "{http://www.w3.org/2000/svg}"

mark = ET.parse(brand / "mux-mark.svg").getroot().find(svg + "path")
foreground = ET.parse(drawable / "ic_launcher_foreground.xml").getroot().find("group")
background = ET.parse(drawable / "ic_launcher_background.xml").getroot().find("path")
assert mark.attrib["d"] == foreground.find("path").attrib[android + "pathData"]
assert foreground.attrib[android + "scaleX"] == foreground.attrib[android + "scaleY"]
color = background.attrib[android + "fillColor"]
translate = " ".join(foreground.attrib[android + name] for name in ["translateX", "translateY"])
scale = foreground.attrib[android + "scaleX"]

# Enlarge the mark about the plate center while preserving its proportions.
art = f"""<svg xmlns="http://www.w3.org/2000/svg" width="1024" height="1024" viewBox="0 0 1024 1024">
<rect x="100" y="100" width="824" height="824" rx="182" fill="{color}"/>
<g transform="translate(100 100) scale({824 / 108}) translate(54 54) scale(1.23) translate(-54 -54) translate({translate}) scale({scale})">
<path fill="#FFFFFF" d="{mark.attrib['d']}"/>
</g>
</svg>"""

with tempfile.TemporaryDirectory(prefix="mux-macos-icon-") as work:
    iconset = pathlib.Path(work) / "mux.iconset"
    iconset.mkdir()
    for size in (16, 32, 128, 256, 512):
        for density, suffix in [(1, ""), (2, "@2x")]:
            pixels = str(size * density)
            output = iconset / f"icon_{size}x{size}{suffix}.png"
            subprocess.run(
                ["rsvg-convert", "--width", pixels, "--height", pixels, "--output", output],
                input=art.encode(), check=True,
            )
    subprocess.run(["/usr/bin/iconutil", "-c", "icns", iconset, "-o", brand / "mux-macos.icns"], check=True)
