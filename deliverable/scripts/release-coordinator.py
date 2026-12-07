#!/usr/bin/env python3
"""Prepare and publish the signed Mux release selected by GitHub Actions."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess
import tarfile
import tempfile
import time
from urllib.error import HTTPError
from urllib.parse import quote
from urllib.request import Request, urlopen
import zipfile


PUBLIC_REPO = "muxmuxmux/mux"
PLAY_PACKAGE = "app.getmux"
PLAY_SCOPE = "https://www.googleapis.com/auth/androidpublisher"
PLAY_API = f"https://androidpublisher.googleapis.com/androidpublisher/v3/applications/{PLAY_PACKAGE}"
PUBLIC_ASSETS = ("mux-android-arm64.apk", "mux-macos-arm64.zip", "mux-source.zip")
PUBLIC_FILES = (*PUBLIC_ASSETS, "SHA256SUMS", "release-manifest.json")


def require(condition, message):
    if not condition:
        raise ValueError(message)


def output(*command):
    return subprocess.check_output(command, text=True).strip()


def sha256(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def notes_path(directory):
    path = directory / "release-notes.md"
    notes = path.read_text()
    require(
        1 <= len(notes.strip()) <= 500
        and not any(ord(char) < 32 and char not in "\n\t" for char in notes),
        "provide 1–500 characters of release notes as accepted by Play",
    )
    return notes.strip()


def validate(args):
    version = args.version if hasattr(args, "version") else None
    code = args.version_code if hasattr(args, "version_code") else None
    if version is not None:
        require(re.fullmatch(r"[1-9][0-9]*\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)", version),
                "use a release version such as 1.0.0 supported by the macOS packager")
    if code is not None:
        require(1 <= code <= 2_100_000_000, "invalid Android version code")


def prepare(args):
    require(re.fullmatch(r"[a-f0-9]{40}", args.revision), "use a full immutable SHA")
    require(output("git", "rev-parse", "HEAD") == args.revision, "checkout does not match selected revision")
    args.directory.mkdir(mode=0o700)
    (args.directory / "release-notes.md").write_text(os.environ.get("MUX_RELEASE_NOTES", ""))
    notes_path(args.directory)
    source = args.directory / "mux-source.zip"
    command = ["git", "archive", "--format=tar", args.revision + "^{tree}", "--", "LICENSE", "deliverable", "fastlane"]
    with subprocess.Popen(command, stdout=subprocess.PIPE) as git, \
            tarfile.open(fileobj=git.stdout, mode="r|") as tracked, \
            zipfile.ZipFile(source, "x") as archive:
        for member in tracked:
            if member.isdir():
                continue
            require(member.isfile(), "source contains a special filesystem entry")
            entry = zipfile.ZipInfo(member.name)
            entry.create_system = 3
            entry.external_attr = (stat.S_IFREG | (member.mode & 0o777)) << 16
            entry.file_size = member.size
            with tracked.extractfile(member) as origin, archive.open(entry, "w") as destination:
                shutil.copyfileobj(origin, destination)
    require(git.returncode == 0, "could not archive the selected source tree")
    with zipfile.ZipFile(source) as archive:
        names = set(archive.namelist())
        require(not archive.comment and {"LICENSE", "deliverable/LICENSE", "deliverable/deps.lock"} <= names,
                "invalid Corresponding Source archive")
        require(not any({"build", ".git", ".jazyk", ".env", "local.properties"} & set(Path(n).parts)
                        for n in names), "Corresponding Source contains private or generated paths")
    digest = sha256(source)
    if args.reviewed_source_sha256:
        require(re.fullmatch(r"[a-f0-9]{64}", args.reviewed_source_sha256)
                and digest == args.reviewed_source_sha256, "reviewed Corresponding Source digest differs")
    print(digest)


def assemble(args):
    assets = {name: sha256(args.directory / name) for name in PUBLIC_ASSETS}
    notes_path(args.directory)
    (args.directory / "release-manifest.json").write_text(json.dumps(
        {"version": args.version, "androidVersionCode": args.version_code, "assets": assets},
        indent=2, sort_keys=True,
    ) + "\n")
    (args.directory / "SHA256SUMS").write_text("".join(f"{digest}  {name}\n" for name, digest in assets.items()))


def verify_assets(args):
    actual = json.loads((args.directory / "release-manifest.json").read_text())
    expected = {name: sha256(args.directory / name) for name in PUBLIC_ASSETS}
    require(actual == {"version": args.version, "androidVersionCode": args.version_code, "assets": expected},
            "public staged artifacts do not match the coordinated manifest")
    require((args.directory / "SHA256SUMS").read_text()
            == "".join(f"{digest}  {name}\n" for name, digest in expected.items()), "checksum manifest mismatch")
    return {name: "sha256:" + sha256(args.directory / name) for name in PUBLIC_FILES}


def github_releases():
    pages = json.loads(output("gh", "api", "--paginate", "--slurp", f"repos/{PUBLIC_REPO}/releases?per_page=100"))
    return [release for page in pages for release in page]


def selected_release(releases, tag):
    matches = [release for release in releases if release["tag_name"] == tag]
    require(len(matches) <= 1, "public release tag is ambiguous")
    return matches[0] if matches else None


def github_check(args, tag):
    releases = github_releases()
    wanted = tuple(map(int, args.version.split(".")))
    with tempfile.TemporaryDirectory() as work:
        for release in releases:
            old_tag = release["tag_name"]
            if release["draft"] or release["prerelease"] or old_tag == tag:
                continue
            require(re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+", old_tag), "unexpected tag in public downloads repository")
            require(tuple(map(int, old_tag[1:].split("."))) < wanted, "public release version would go backwards")
            manifest = Path(work) / "manifest.json"
            subprocess.run(
                ["gh", "release", "download", old_tag, "--repo", PUBLIC_REPO,
                 "--pattern", "release-manifest.json", "--output", manifest], check=True,
            )
            prior = json.loads(manifest.read_text())
            require(type(prior["androidVersionCode"]) is int and prior["androidVersionCode"] < args.version_code,
                    "direct Android version code must advance")
            manifest.unlink()
    return selected_release(releases, tag)


def verify_github_release(args, release, expected):
    require(release and release["tag_name"] == f"v{args.version}"
            and type(release["id"]) is int and release["id"] > 0 and release["name"] == f"Mux {args.version}"
            and (release["body"] or "").strip() == notes_path(args.directory) and not release["prerelease"],
            "existing public release details differ from the selected release")
    assets = {asset["name"]: asset.get("digest") for asset in release["assets"]}
    require(len(assets) == len(release["assets"]), "duplicate assets in public release")
    require(all(name in expected and expected[name] == digest for name, digest in assets.items()),
            "existing public release asset differs")
    require(all(asset["state"] == "uploaded" for asset in release["assets"]), "public release asset is not uploaded")
    require(release["draft"] or assets == expected, "published public release assets are incomplete")
    return assets


def github_draft(args, expected, release):
    tag = f"v{args.version}"
    if release is None:
        public_main = output("gh", "api", f"repos/{PUBLIC_REPO}/git/ref/heads/main", "--jq", ".object.sha")
        require(re.fullmatch(r"[a-f0-9]{40}", public_main), "cannot pin the public downloads repository target")
        subprocess.run(
            ["gh", "release", "create", tag, "--repo", PUBLIC_REPO, "--target", public_main, "--draft",
             "--title", f"Mux {args.version}", "--notes-file", str(args.directory / "release-notes.md")], check=True,
        )
        release = selected_release(github_releases(), tag)
    asset_digests = verify_github_release(args, release, expected)
    require(release["draft"], "GitHub release changed while preparing its draft")
    missing = [str(args.directory / name) for name in expected if name not in asset_digests]
    if missing:
        subprocess.run(["gh", "release", "upload", tag, "--repo", PUBLIC_REPO, *missing], check=True)
    # The unchanged title proves Contents write access, even on a complete draft from an earlier run.
    # Omitting the draft flag ensures this edit cannot change publication state.
    result = json.loads(output("gh", "api", "--method", "PATCH", f"repos/{PUBLIC_REPO}/releases/{release['id']}",
                               "-f", f"name={release['name']}"))
    verify_github_draft(args, expected, release["id"], result)
    return release["id"]


def verify_github_draft(args, expected, release_id, release):
    require(verify_github_release(args, release, expected) == expected
            and release["id"] == release_id and release["draft"], "verified GitHub draft changed")


def publish_github(args, expected, release_id):
    current = json.loads(output("gh", "api", f"repos/{PUBLIC_REPO}/releases/{release_id}"))
    require(verify_github_release(args, current, expected) == expected and current["id"] == release_id,
            "GitHub draft assets changed before publication")
    if current["draft"]:
        result = json.loads(output("gh", "api", "--method", "PATCH", f"repos/{PUBLIC_REPO}/releases/{release_id}",
                                   "-F", "draft=false", "-f", "make_latest=true"))
        require(verify_github_release(args, result, expected) == expected
                and result["id"] == release_id and not result["draft"], "GitHub publication did not read back")


class Play:
    def __init__(self, track):
        from google.auth.transport.requests import Request as GoogleRequest
        from google.auth.exceptions import GoogleAuthError
        from google.oauth2.service_account import Credentials

        require(track in {"internal", "qa"}, "the approved Play track must be the Internal test track")
        self.track = track
        identity = json.loads(os.environ["MUX_PLAY_SERVICE_ACCOUNT"])
        credentials = Credentials.from_service_account_info(identity, scopes=[PLAY_SCOPE])
        try:
            credentials.refresh(GoogleRequest())
        except GoogleAuthError:
            raise ValueError("could not authenticate the approved Play service account") from None
        self.token = credentials.token

    def call(self, method, path, data=None, bundle=None):
        content_type = "application/octet-stream" if bundle else "application/json"
        if bundle:
            endpoint = PLAY_API.replace("/androidpublisher/", "/upload/androidpublisher/") + path + "?uploadType=media"
            body = bundle
        else:
            endpoint = PLAY_API + path
            body = json.dumps(data).encode() if data is not None else None
        request = Request(endpoint, data=body, method=method, headers={
            "Authorization": "Bearer " + self.token,
            "Content-Type": content_type,
        })
        try:
            with urlopen(request, timeout=600 if bundle else 45) as response:
                raw = response.read()
        except HTTPError as error:
            raise ValueError(f"Play API {method} returned HTTP {error.code}") from None
        return json.loads(raw) if raw else {}

    def edit(self):
        edit = self.call("POST", "/edits", data={})["id"]
        require(re.fullmatch(r"[A-Za-z0-9._-]+", edit), "unexpected Play edit identity")
        return "/edits/" + quote(edit, safe="")

    def read_track(self, edit):
        track = self.call("GET", f"{edit}/tracks/{self.track}")
        require(track.get("track") == self.track, "authenticated Play track differs from configured track")
        return track

    def validate(self, edit, code, bundle_sha):
        track = self.read_track(edit)
        tracks = self.call("GET", f"{edit}/tracks").get("tracks", [])
        bundles = self.call("GET", f"{edit}/bundles").get("bundles", [])
        deployed = [int(v) for track_state in tracks for release in track_state.get("releases", [])
                    for v in release.get("versionCodes", [])]
        uploaded = [int(bundle["versionCode"]) for bundle in bundles]
        same = [bundle for bundle in bundles if int(bundle["versionCode"]) == code]
        existing = [release for release in track.get("releases", []) if str(code) in release.get("versionCodes", [])]
        if same:
            require(len(same) == 1 and same[0].get("sha256", "").lower() == bundle_sha
                    and len(existing) == 1 and existing[0].get("status") == "completed"
                    and max([*deployed, *uploaded, code]) == code, "Play version code is already used")
            return existing[0]
        require(not deployed and not uploaded or code > max([*deployed, *uploaded]), "Play version code must advance")
        return None


def same_play_release(existing, wanted):
    if not existing:
        return False
    require(all(existing.get(key) == value for key, value in wanted.items()),
            "existing Play release details differ")
    return True


def read_play(service, code, digest, wanted):
    edit = service.edit()
    try:
        return same_play_release(service.validate(edit, code, digest), wanted)
    finally:
        service.call("DELETE", edit)


def publish_play(service, code, bundle, digest, wanted):
    edit = service.edit()
    commit_attempted = False
    commit_failed = False
    try:
        if same_play_release(service.validate(edit, code, digest), wanted):
            return
        uploaded = service.call("POST", edit + "/bundles", bundle=bundle.read_bytes())
        require(int(uploaded["versionCode"]) == code and uploaded.get("sha256", "").lower() == digest,
                "uploaded App Bundle version or digest differs")
        service.call("PUT", f"{edit}/tracks/{service.track}", data={"track": service.track, "releases": [wanted]})
        service.call("POST", edit + ":validate", data={})
        commit_attempted = True
        try:
            service.call("POST", edit + ":commit", data={})
        except (OSError, ValueError):
            # The request may have committed before its response was lost. Reconcile the
            # authenticated track rather than issuing a second upload or commit.
            commit_failed = True
    finally:
        if not commit_attempted:
            service.call("DELETE", edit)
    for delay in (0, 1, 2):
        if delay:
            time.sleep(delay)
        if read_play(service, code, digest, wanted):
            return
    if commit_failed:
        raise ValueError("Play commit is unconfirmed; retry the same publish job after checking the track")
    raise ValueError("Play did not read back the deployed bundle")


def publish(args):
    expected = verify_assets(args)
    tag = f"v{args.version}"
    prior = github_check(args, tag)
    if prior:
        verify_github_release(args, prior, expected)
    service = Play(os.environ["MUX_PLAY_INTERNAL_TRACK"])
    bundle = args.directory / "mux-play.aab"
    digest = sha256(bundle)
    wanted = {"name": f"Mux {args.version}", "versionCodes": [str(args.version_code)],
              "status": "completed", "releaseNotes": [{"language": "en-US", "text": notes_path(args.directory)}]}
    play_done = read_play(service, args.version_code, digest, wanted)
    if prior and not prior["draft"]:
        require(play_done, "GitHub release is already public but the exact Play release is missing")
        print("Verified existing GitHub and Play Internal releases")
        return
    draft = github_draft(args, expected, prior)
    print("Verified complete GitHub draft and Contents write permission", flush=True)
    if not play_done:
        publish_play(service, args.version_code, bundle, digest, wanted)
    print("Verified Play Internal testing release", args.version_code, flush=True)
    publish_github(args, expected, draft)
    print("Verified public GitHub release", tag)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    command_handlers = {"prepare": prepare, "assemble": assemble, "publish": publish}
    for name in command_handlers:
        command = commands.add_parser(name)
        command.add_argument("--version", required=True)
        command.add_argument("--version-code", type=int, required=True)
        command.add_argument("--directory", type=Path, required=True)
    commands.choices["prepare"].add_argument("--revision", required=True)
    commands.choices["prepare"].add_argument("--reviewed-source-sha256", default="")
    args = parser.parse_args()
    try:
        validate(args)
        command_handlers[args.command](args)
    except (KeyError, OSError, ValueError, subprocess.SubprocessError) as error:
        # Avoid serializing credential objects, request URLs or remote response contents.
        parser.exit(1, f"Release stopped: {error}\n" if type(error) is ValueError else
                    f"Release stopped: {type(error).__name__}\n")


if __name__ == "__main__":
    main()
