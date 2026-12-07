#!/usr/bin/env python3
"""Build and verify a mux APK against a reviewed source snapshot."""

import argparse
import hashlib
import json
import os
from pathlib import Path, PurePosixPath
import re
import shutil
import stat
import subprocess
import tempfile
import zipfile


PACKAGE = "io.most.app"
DEBUG_CERT = "313ba133c565062a4151a30a03c074a3f78d95b3ea11a4ce1148579db288badc"
SIGNATURE_ENTRY = re.compile(
    r"META-INF/(?:MANIFEST\.MF|[^/]+\.(?:SF|RSA|DSA|EC)|SIG-[^/]+)", re.I
)


def sha256(stream):
    digest = hashlib.sha256()
    for chunk in iter(lambda: stream.read(1024 * 1024), b""):
        digest.update(chunk)
    return digest.hexdigest()


def file_digest(path):
    with path.open("rb") as stream:
        return sha256(stream)


def fingerprint(value):
    value = value.replace(":", "").lower()
    if not re.fullmatch(r"[0-9a-f]{64}", value):
        raise argparse.ArgumentTypeError("expected a SHA-256 fingerprint")
    return value


def run(*command, capture=False):
    return subprocess.run(command, check=True, text=True, capture_output=capture).stdout


def extract_source(source, root):
    with zipfile.ZipFile(source) as archive:
        if archive.comment:
            raise ValueError("source ZIP must have no archive comment")
        seen = set()
        for entry in archive.infolist():
            path = PurePosixPath(entry.filename)
            mode = entry.external_attr >> 16
            if (
                not path.parts
                or path.is_absolute()
                or ".." in path.parts
                or ".git" in {part.lower() for part in path.parts}
                or "\\" in entry.filename
                or path in seen
                or stat.S_IFMT(mode) not in (0, stat.S_IFREG, stat.S_IFDIR)
            ):
                raise ValueError("source ZIP contains an unsafe entry")
            seen.add(path)
            target = root.joinpath(*path.parts)
            if entry.is_dir():
                target.mkdir(parents=True, exist_ok=True)
            else:
                target.parent.mkdir(parents=True, exist_ok=True)
                with archive.open(entry) as stream, target.open("xb") as output:
                    shutil.copyfileobj(stream, output)
                if mode & 0o111:
                    target.chmod(0o700)
    for required in ("LICENSE", "deliverable/LICENSE", "deliverable/deps.lock"):
        if not (root / required).is_file():
            raise ValueError(f"source ZIP is missing {required}")


def check_metadata(args, apk):
    badging = run(args.build_tools / "aapt", "dump", "badging", apk, capture=True)
    package_lines = [line for line in badging.splitlines() if line.startswith("package:")]
    if len(package_lines) != 1:
        raise ValueError("APK has no unique package metadata")
    fields = dict(re.findall(r"(\w+)='([^']*)'", package_lines[0]))
    expected = dict(name=PACKAGE, versionCode=args.version_code, versionName=args.version_name)
    if any(fields.get(key) != value for key, value in expected.items()) or "split" in fields:
        raise ValueError("APK package, version or split status does not match the release")
    if re.search(r"^application-debuggable\b", badging, re.M):
        raise ValueError("debuggable APK rejected")
    if "application-label:'mux'" not in badging.splitlines():
        raise ValueError("APK default application label must be mux")


def payload(apk, *, signed):
    with zipfile.ZipFile(apk) as archive:
        entries = archive.infolist()
        if len({entry.filename for entry in entries}) != len(entries):
            raise ValueError("APK contains duplicate ZIP entries")
        hashes = {}
        for entry in entries:
            if SIGNATURE_ENTRY.fullmatch(entry.filename):
                if not signed:
                    raise ValueError("unsigned APK already contains signature entries")
                continue
            with archive.open(entry) as stream:
                hashes[entry.filename] = sha256(stream)
        return hashes


def build(args, record):
    args.stage.mkdir(mode=0o700)
    with tempfile.TemporaryDirectory(dir=args.stage) as directory:
        root = Path(directory)
        source = root / "source.zip"
        shutil.copyfile(args.source, source)
        if file_digest(source) != args.source_sha256:
            raise ValueError("copied source ZIP does not match the approved digest")
        extract_source(source, root / "source")
        deliverable = root / "source" / "deliverable"
        run(deliverable / "scripts" / "build-all.sh")
        subprocess.run(
            [
                "./gradlew", "--no-daemon",
                f"-PmuxReleaseVersionCode={args.version_code}",
                f"-PmuxReleaseVersionName={args.version_name}",
                ":android:assembleRelease",
            ],
            cwd=deliverable / "app", check=True,
        )
        apk = deliverable / "app/android/build/outputs/apk/release/android-release-unsigned.apk"
        check_metadata(args, apk)
        payload(apk, signed=False)
        result = subprocess.run(
            [args.build_tools / "apksigner", "verify", apk], capture_output=True
        )
        if result.returncode != 1 or b"DOES NOT VERIFY" not in result.stderr:
            raise ValueError("expected an unsigned release APK")
        unsigned = args.stage / "mux-unsigned.apk"
        shutil.copyfile(apk, unsigned)
        record["unsignedSha256"] = file_digest(unsigned)
    (args.stage / "build.json").write_text(json.dumps(record, indent=2) + "\n")
    print(f"{record['unsignedSha256']}  {unsigned.name}")


def verify(args, record):
    unsigned = args.stage / "mux-unsigned.apk"
    record["unsignedSha256"] = file_digest(unsigned)
    if json.loads((args.stage / "build.json").read_text()) != record:
        raise ValueError("staged APK does not match the reviewed-source build record")
    check_metadata(args, args.apk)
    certificates = run(
        args.build_tools / "apksigner", "verify", "--print-certs", args.apk, capture=True
    )
    signers = re.findall(r"^Signer #\d+ certificate SHA-256 digest: ([0-9a-fA-F]+)$",
                         certificates, re.M)
    if [value.lower() for value in signers] != [args.cert_sha256]:
        raise ValueError("APK signer differs from the approved app signing certificate")
    if args.cert_sha256 == DEBUG_CERT or re.search(
        r"^Signer #\d+ certificate DN: .*\bCN=Android Debug\b", certificates, re.M | re.I
    ):
        raise ValueError("Android debug signing certificate rejected")
    if payload(unsigned, signed=False) != payload(args.apk, signed=True):
        raise ValueError("signed APK payload differs from the staged build")
    print(f"App signing certificate SHA-256 {args.cert_sha256}")
    print(f"{file_digest(args.apk)}  {args.apk.name}")
    print(f"{args.source_sha256}  {args.source.name}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    for command in ("build", "verify"):
        options = commands.add_parser(command)
        options.add_argument("--source", type=Path, required=True)
        options.add_argument("--source-sha256", type=fingerprint, required=True)
        options.add_argument("--version-code", required=True)
        options.add_argument("--version-name", required=True)
        options.add_argument("--build-tools", type=Path, required=True)
        options.add_argument("--stage", type=Path, required=True)
    commands.choices["verify"].add_argument("--apk", type=Path, required=True)
    commands.choices["verify"].add_argument("--cert-sha256", type=fingerprint, required=True)
    args = parser.parse_args()
    if not re.fullmatch(r"[1-9][0-9]{0,9}", args.version_code):
        parser.error("--version-code must be a positive decimal integer")
    if not args.version_name:
        parser.error("--version-name must be nonempty")
    try:
        args.build_tools = args.build_tools.resolve()
        for tool in ("aapt", "apksigner"):
            if not os.access(args.build_tools / tool, os.X_OK):
                raise ValueError(f"Android SDK tool {tool} is unavailable")
        if file_digest(args.source) != args.source_sha256:
            raise ValueError("source ZIP does not match the approved digest")
        record = {
            "package": PACKAGE,
            "versionCode": args.version_code,
            "versionName": args.version_name,
            "sourceSha256": args.source_sha256,
        }
        if args.command == "build":
            build(args, record)
        else:
            verify(args, record)
    except (ValueError, OSError, subprocess.CalledProcessError, zipfile.BadZipFile) as error:
        parser.exit(1, f"mux APK staging failed: {error}\n")


if __name__ == "__main__":
    main()
