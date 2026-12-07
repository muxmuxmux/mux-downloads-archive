#!/usr/bin/env python3
"""Verify generated release Android metadata and native page alignment."""

import argparse
from pathlib import Path
import re
import runpy
import subprocess
import tempfile
import zipfile


def run(*args):
    return subprocess.check_output(args, text=True)


def require(ok, reason):
    if not ok:
        raise ValueError(reason)


def inspect_apk(apk, sdk, package, version, code, target, forbidden):
    badging = run(sdk / "aapt", "dump", "badging", apk)
    match = re.search(r"^package: (.+)$", badging, re.M)
    require(match is not None, "APK package metadata missing")
    fields = dict(re.findall(r"(\w+)='([^']*)'", match[1]))
    require(fields.get("name") == package and fields.get("versionName") == version
            and fields.get("versionCode") == code and "split" not in fields,
            "APK identity or version differs")
    require(f"targetSdkVersion:'{target}'" in badging.splitlines(), "unexpected Android target SDK")
    require("native-code: 'arm64-v8a'" in badging.splitlines(), "unexpected APK native ABIs")
    require("application-debuggable" not in badging, "APK is debuggable")
    for permission in forbidden:
        require(not re.search(r"^uses-permission[^ ]*: name='" + re.escape(permission) + r"'", badging, re.M),
                "APK declares unexpected permission " + permission)
    run(sdk / "zipalign", "-c", "-P", "16", "4", apk)
    with zipfile.ZipFile(apk) as entries, tempfile.TemporaryDirectory() as work:
        libraries = [n for n in entries.namelist() if n.startswith("lib/arm64-v8a/") and n.endswith(".so")]
        require("lib/arm64-v8a/libmost.so" in libraries, "native core is missing")
        for library in libraries:
            filename = Path(work) / Path(library).name
            filename.write_bytes(entries.read(library))
            elf = run("readelf", "-lW", filename)
            aligned = [int(line.split()[-1], 0) for line in elf.splitlines() if line.strip().startswith("LOAD ")]
            require(aligned and min(aligned) >= 16384, "native library has a sub-16 KiB LOAD segment")
    return badging


def play_bundle(bundle, sdk, bundletool, version, code):
    config = run("java", "-jar", bundletool, "dump", "config", f"--bundle={bundle}")
    require("PAGE_ALIGNMENT_16K" in config, "Play bundle does not declare 16 KiB alignment")
    with tempfile.TemporaryDirectory() as work:
        dest = Path(work)
        apkset = dest / "play-test-apks.apks"
        run("java", "-jar", bundletool, "build-apks", f"--bundle={bundle}", f"--output={apkset}", "--mode=universal")
        with zipfile.ZipFile(apkset) as archive:
            apk = dest / "play-test.apk"
            apk.write_bytes(archive.read("universal.apk"))
        # READ_CALL_LOG and USE_FULL_SCREEN_INTENT stay under the approved Play declarations
        # (android-release.md "Play internal testing").
        inspect_apk(apk, sdk, "app.getmux", version, code, "36", {
            "android.permission.USE_EXACT_ALARM",
        })


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("channel", choices=["fdroid", "play", "direct"])
    parser.add_argument("artifact", type=Path)
    parser.add_argument("version")
    parser.add_argument("version_code")
    parser.add_argument("build_tools", type=Path)
    parser.add_argument("bundletool", nargs="?", type=Path)
    parser.add_argument("--unsigned-bundle", type=Path)
    args = parser.parse_args()
    if args.channel == "play":
        require(args.bundletool is not None, "bundletool is required for Play validation")
        if args.unsigned_bundle:
            payload = runpy.run_path(str(Path(__file__).with_name("mux-apk.py")))["payload"]
            require(payload(args.unsigned_bundle, signed=False) == payload(args.artifact, signed=True),
                    "signed App Bundle payload differs from its checked build")
        play_bundle(args.artifact, args.build_tools, args.bundletool, args.version, args.version_code)
    else:
        restricted = {"android.permission.REQUEST_INSTALL_PACKAGES", "android.permission.UPDATE_PACKAGES_WITHOUT_USER_ACTION"} if args.channel == "fdroid" else set()
        inspect_apk(args.artifact, args.build_tools, "io.most.app", args.version, args.version_code, "35", restricted)
        if args.channel == "fdroid":
            apk_cert = subprocess.run([args.build_tools / "apksigner", "verify", args.artifact], capture_output=True)
            require(apk_cert.returncode == 1 and b"DOES NOT VERIFY" in apk_cert.stderr, "expected a genuinely unsigned F-Droid APK")
    print("Verified " + args.channel + " Android output")


if __name__ == "__main__":
    main()
