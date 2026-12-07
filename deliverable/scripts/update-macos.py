#!/usr/bin/env python3
"""Local Mac releases.

Set up after a verified manual install:
  update-macos.py configure SIGNED_SHA /path/to/the/verified/mux.app
  launchctl bootstrap "gui/$(id -u)" "$HOME/Library/LaunchAgents/io.most.desktop.updater.plist"

From a clean, reviewed integration checkout, promote its signed HEAD:
  update-macos.py request

To switch a configured installation to stable signing, quit mux and pause its helper:
  update-macos.py adopt-developer-id SIGNED_SHA /path/to/the/verified/mux.app

To unblock a failed revision, fix the problem and promote from the same clean checkout
again. To adopt a migration release, boot out the agent, follow the protected manual
upgrade procedure, then configure against the new installed bundle and bootstrap again.
"""

import argparse
import contextlib
import ctypes
import fcntl
import hashlib
import json
import os
import pathlib
import plistlib
import re
import shutil
import socket
import sqlite3
import subprocess
import sys
import tempfile
import time
from datetime import datetime

REF = "refs/mux/desktop-release"
LABEL = "io.most.desktop.updater"
IDENTIFIER = "io.most.desktop"
BUNDLE = pathlib.Path("deliverable/app/desktop/build/compose/binaries/main/app/mux.app")
MIGRATIONS = (
    "deliverable/core/store/schema.go",
    "deliverable/core/graph/schema.go",
)
SQLITE_MODULES = {"github.com/mattn/go-sqlite3", "modernc.org/sqlite", "github.com/ncruces/go-sqlite3"}
SHA = re.compile(r"[0-9a-f]{40}")
TEAM = re.compile(r"[A-Z0-9]{10}")
SIGNING_ITEMS = {
    ".": IDENTIFIER,
    "Contents/MacOS/mux-host": "mux-host",
    "Contents/MacOS/mux-auth": "mux-auth",
}


def command(*argv, cwd=None, capture=True, check=True, log=None, env=None):
    return subprocess.run(
        argv, cwd=cwd, check=check, text=True, env=env,
        stdout=subprocess.PIPE if capture else log,
        stderr=subprocess.PIPE if capture else subprocess.STDOUT,
    )


def git(repo, *args):
    return command("/usr/bin/git", "-C", repo, *args).stdout.strip()


def signed(revision, repo):
    status, fingerprint = git(repo, "show", "-s", "--format=%G? %GP", revision).split()
    if status != "G" or not re.fullmatch(r"[0-9A-F]{40,64}", fingerprint):
        raise RuntimeError("Release commit must have a trusted Git signature")
    return fingerprint


def bundle_hash(bundle):
    if not bundle.is_dir() or bundle.is_symlink():
        raise RuntimeError(f"Expected an app bundle directory at {bundle}")
    command("/usr/bin/codesign", "--verify", "--deep", "--strict", bundle)
    output = command("/usr/bin/codesign", "-dvvv", bundle).stderr
    if f"Identifier={IDENTIFIER}" not in output.splitlines():
        raise RuntimeError("Unexpected macOS bundle identifier")
    match = re.search(r"^CDHash=([0-9a-f]+)$", output, re.MULTILINE)
    if not match:
        raise RuntimeError("Bundle signature lacks a CDHash")
    return match[1]


def developer_id_profile(bundle):
    """Record and check the identities of the app and code that uses macOS services."""
    codesign = "/usr/bin/codesign"
    requirements = {}
    team, authority = "", ""
    for relative, identifier in SIGNING_ITEMS.items():
        item = bundle / relative
        details = command(codesign, "--display", "--verbose=4", item).stderr
        fields = details.splitlines()
        if relative == "." and "Signature=adhoc" in fields:
            return None
        item_authority = next((line.partition("=")[2] for line in fields
                               if line.startswith("Authority=Developer ID Application:")), "")
        item_team = next((line.partition("=")[2] for line in fields if line.startswith("TeamIdentifier=")), "")
        if (not item_authority or not TEAM.fullmatch(item_team)
                or f"Identifier={identifier}" not in fields
                or not any(line.startswith("Timestamp=") for line in fields)
                or not re.search(r"^CodeDirectory .*flags=.*\(runtime\)", details, re.MULTILINE)):
            raise RuntimeError(f"Expected hardened, timestamped Developer ID signing for {identifier}")
        if relative == ".":
            team, authority = item_team, item_authority
        if item_team != team or item_authority != authority:
            raise RuntimeError(f"Signing authority differs for {identifier}")
        displayed = command(codesign, "--display", "-r-", item)
        description = displayed.stdout + displayed.stderr
        requirement = re.search(r"^designated => (.+)$", description, re.MULTILINE)
        if requirement is None:
            raise RuntimeError(f"Missing designated code-signing requirement for {identifier}")
        requirements[relative] = requirement[1]
    return {"team": team, "authority": authority, "requirements": requirements}


def require_signing(bundle, expected):
    if developer_id_profile(bundle) != expected:
        raise RuntimeError("Application or helper signer changed from the enrolled identity")
    if expected:
        for relative, requirement in expected["requirements"].items():
            command("/usr/bin/codesign", "--verify", "--strict", "-R", "=" + requirement, bundle / relative)


def local_signing_environment(profile):
    identities = command("/usr/bin/security", "find-identity", "-v", "-p", "codesigning").stdout
    candidates = [fingerprint for fingerprint, authority in
                  re.findall(r'^\s*\d+\) ([A-Fa-f0-9]{40}) "([^"]+)"\s*$', identities, re.MULTILINE)
                  if authority == profile["authority"]]
    if len(candidates) != 1:
        raise RuntimeError("Expected one available enrolled Developer ID identity in the Keychain")
    env = dict(os.environ, APPLE_SIGNING_IDENTITY=candidates[0], APPLE_TEAM_ID=profile["team"])
    env.pop("MUX_MACOS_SIGNING_KEYCHAIN", None)
    return env


def verified_release(bundle, ref):
    digest = bundle_hash(bundle)
    info = core_build_info(bundle)
    fields = {line.strip().removeprefix("build\t") for line in info.splitlines()}
    if {f"vcs.revision={ref}", "vcs.modified=false"} - fields:
        raise RuntimeError("The packaged Core does not match the exact clean Git release")
    tags = next((line.partition("=")[2].split(",") for line in fields if line.startswith("-tags=")), ())
    if "sqlite_fts5" not in tags:
        raise RuntimeError("The packaged Core is missing SQLite FTS5")
    return digest


def core_build_info(bundle):
    return command("go", "version", "-m", bundle / "Contents/MacOS/libmost.dylib").stdout


def stored_schemas(bundle):
    """Fingerprint fresh offline databases. The host never opens the user's data for this."""
    with tempfile.TemporaryDirectory(prefix="mux-test.", dir="/private/tmp") as directory:
        root = pathlib.Path(directory)
        host = subprocess.Popen(
            [bundle / "Contents/MacOS/mux-host", "--synthetic", root, "offline"],
            stdout=subprocess.DEVNULL,
        )
        try:
            def call(method):
                with socket.socket(socket.AF_UNIX) as client:
                    client.settimeout(5)
                    client.connect(str(root / "core.sock"))
                    client.sendall(json.dumps({"method": method}).encode() + b"\n")
                    with client.makefile("rb") as response:
                        frame = json.loads(response.readline())
                    if not frame["ok"]:
                        raise RuntimeError(f"Offline Core rejected {method} during schema verification")
                    return frame.get("result")

            deadline = time.monotonic() + 30
            while True:
                try:
                    if call("core.info")["ready"]:
                        break
                except (FileNotFoundError, ConnectionRefusedError):
                    pass
                if time.monotonic() >= deadline or host.poll() is not None:
                    raise RuntimeError("Offline Core would not become ready for schema verification")
                time.sleep(0.1)
            call("desktop.stop")
            if host.wait(timeout=15) != 0:
                raise RuntimeError("Offline Core exited during schema verification")
            fingerprints = {}
            for name, version_sql in (
                ("most.db", "SELECT version FROM most_version"),
                ("graph.db", "SELECT value FROM g_meta WHERE key='version'"),
            ):
                path = root / "data" / name
                if not path.is_file():
                    fingerprints[name] = None
                    continue
                # Only the stopped disposable host ever writes this fixture. Fold its WAL
                # into the snapshot before immutable inspection; immutable mode ignores WAL.
                uri = path.as_uri()
                wal = path.with_name(f"{name}-wal")
                if wal.exists() and wal.stat().st_size:
                    with contextlib.closing(sqlite3.connect(f"{uri}?mode=rw", uri=True)) as writable:
                        checkpoint = writable.execute("PRAGMA wal_checkpoint(TRUNCATE)").fetchone()
                    if checkpoint is None or checkpoint[0] or (wal.exists() and wal.stat().st_size):
                        raise RuntimeError(f"Offline {name} could not checkpoint its WAL")
                uri += "?mode=ro&immutable=1"
                with contextlib.closing(sqlite3.connect(uri, uri=True)) as db:
                    if db.execute("PRAGMA quick_check").fetchall() != [("ok",)]:
                        raise RuntimeError(f"Offline {name} failed integrity verification")
                    version = str(db.execute(version_sql).fetchone()[0])
                    rows = db.execute(
                        "SELECT type,name,tbl_name,sql FROM sqlite_schema ORDER BY type,name"
                    ).fetchall()
                digest = hashlib.sha256(json.dumps(rows).encode()).hexdigest()
                fingerprints[name] = {"version": version, "digest": digest}
        finally:
            if host.poll() is None:
                host.terminate()
                host.wait(timeout=15)
    dependencies = []
    for line in core_build_info(bundle).splitlines():
        fields = line.strip().split("\t")
        if fields[0] == "dep" and len(fields) > 1 and fields[1] in SQLITE_MODULES:
            dependencies.append(fields[1:])
    return {"databases": fingerprints, "sqlite": sorted(dependencies)}


def exchange(left, right):
    # Darwin RENAME_SWAP exchanges two directory entries atomically on the same volume.
    renameatx = ctypes.CDLL(None, use_errno=True).renameatx_np
    renameatx.argtypes = (ctypes.c_int, ctypes.c_char_p, ctypes.c_int, ctypes.c_char_p, ctypes.c_uint)
    if renameatx(-2, os.fsencode(left), -2, os.fsencode(right), 0x00000002):
        error = ctypes.get_errno()
        raise OSError(error, os.strerror(error))


def atomic_file(path, data):
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as temp:
        staging = pathlib.Path(temp.name)
        try:
            temp.write(data)
            temp.flush()
            os.fsync(temp.fileno())
            os.replace(staging, path)
        finally:
            staging.unlink(missing_ok=True)


def write_json(path, data):
    atomic_file(path, (json.dumps(data, sort_keys=True) + "\n").encode())


def read_json(path):
    return json.loads(path.read_text()) if path.exists() else None


def running():
    for name in ("mux", "mux-host"):
        result = command("/usr/bin/pgrep", "-x", name, check=False)
        if result.returncode == 0:
            return True
        if result.returncode != 1:
            raise RuntimeError(f"Could not check whether {name} is running")
    return False


class Updater:
    def __init__(self, state, app):
        self.state = state
        self.app = app
        self.slots = app.parent / ".mux-local-update"
        self.rollback = self.slots / "rollback.app"
        self.receipt = state / "installed.json"
        self.pending = state / "request"
        self.config = state / "config.json"
        self.failed = state / "failed.json"
        self.transaction = state / "transaction.json"
        self.staged = state / "staged.json"
        self.log = state / "update.log"

    @contextlib.contextmanager
    def locked(self):
        self.state.mkdir(mode=0o700, parents=True, exist_ok=True)
        self.require_private(self.state)
        with (self.state / "update.lock").open("a") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            yield

    @staticmethod
    def require_private(path):
        info = path.stat()
        if path.is_symlink() or info.st_uid != os.getuid() or info.st_mode & 0o077:
            raise RuntimeError(f"Expected a private user-owned directory: {path}")

    def record(self, message):
        with self.log.open("a") as log:
            print(datetime.now().astimezone().isoformat(timespec="seconds"), message, file=log)

    def stage_path(self, ref):
        if not SHA.fullmatch(ref):
            raise RuntimeError("Invalid release revision")
        return self.slots / f"candidate-{ref}.app"

    def configure(self, repo, ref, artifact, agents):
        if self.transaction.exists():
            raise RuntimeError("Resolve the current bundle swap before reconfiguring")
        ref = git(repo, "rev-parse", "--verify", f"{ref}^{{commit}}")
        fingerprint = signed(ref, repo)
        digest = verified_release(artifact, ref)
        if verified_release(self.app, ref) != digest:
            raise RuntimeError("The installed app does not match the verified baseline artifact")
        signing = developer_id_profile(artifact)
        previous = read_json(self.receipt) or {}
        if previous.get("signing") and previous["signing"] != signing:
            raise RuntimeError("Configuration would change the enrolled Developer ID identity")
        require_signing(self.app, signing)
        if read_json(self.staged):
            self.discard_stage()
        schema = stored_schemas(artifact)
        git(repo, "update-ref", REF, ref)
        write_json(self.config, {"repo": str(repo), "fingerprint": fingerprint})
        write_json(self.receipt, {"ref": ref, "digest": digest, "schema": schema, "signing": signing})
        atomic_file(self.pending, (ref + "\n").encode())
        self.failed.unlink(missing_ok=True)
        script = self.state / "update-macos.py"
        atomic_file(script, pathlib.Path(__file__).read_bytes())
        agents.mkdir(parents=True, exist_ok=True)
        job = {
            "Label": LABEL,
            "ProgramArguments": ["/usr/bin/python3", str(script), "run"],
            "EnvironmentVariables": {"PATH": "/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin"},
            "RunAtLoad": True,
            "WatchPaths": [str(self.pending)],
            "StartInterval": 300,
            "StandardOutPath": str(self.log),
            "StandardErrorPath": str(self.log),
        }
        atomic_file(agents / f"{LABEL}.plist", plistlib.dumps(job))
        self.record(f"Configured baseline {ref}")

    def adopt_developer_id(self, repo, ref, artifact):
        settings, prior = read_json(self.config), read_json(self.receipt)
        if not settings or not prior:
            raise RuntimeError("Configure the installed baseline before adopting Developer ID")
        configured_repo = settings["repo"]
        if git(repo, "rev-parse", "--path-format=absolute", "--git-common-dir") != git(
            configured_repo, "rev-parse", "--path-format=absolute", "--git-common-dir"
        ):
            raise RuntimeError("Use a checkout of the configured repository")
        if running():
            raise RuntimeError("Quit mux and pause its helper before adopting Developer ID")
        journal = read_json(self.transaction)
        if journal:
            self.require_private(self.slots)
            self.reconcile(journal)
            prior = read_json(self.receipt)
        ref = git(repo, "rev-parse", "--verify", "--end-of-options", f"{ref}^{{commit}}")
        if signed(ref, repo) != settings["fingerprint"]:
            raise RuntimeError("Release signer differs from the installed baseline")
        digest = verified_release(artifact, ref)
        signing = developer_id_profile(artifact)
        if not signing:
            raise RuntimeError("Choose a verified Developer ID–signed app")
        if prior.get("signing"):
            if prior["ref"] == ref and prior["digest"] == digest and prior["signing"] == signing:
                if verified_release(self.app, ref) != digest:
                    raise RuntimeError("The installed bundle no longer matches the configured receipt")
                require_signing(self.app, signing)
                atomic_file(self.state / "update-macos.py", pathlib.Path(__file__).read_bytes())
                return
            raise RuntimeError("The updater already has an enrolled Developer ID identity")
        local_signing_environment(signing)
        require_signing(artifact, signing)
        if verified_release(self.app, prior["ref"]) != prior["digest"]:
            raise RuntimeError("The installed bundle no longer matches the configured receipt")
        require_signing(self.app, prior.get("signing"))
        current = git(configured_repo, "rev-parse", "--verify", REF)
        if current != prior["ref"] and current != ref:
            raise RuntimeError("Finish the pending update before adopting Developer ID")
        self.require_compatible_source(repo, prior["ref"], ref)
        self.slots.mkdir(mode=0o700, exist_ok=True)
        self.require_private(self.slots)
        self.discard_stage()
        target = self.stage_path(ref)
        if target.exists():
            raise RuntimeError("An unrecognized candidate occupies the enrollment staging path")
        try:
            command("/usr/bin/ditto", artifact, target)
            if verified_release(target, ref) != digest:
                raise RuntimeError("The copied bundle differs from the verified release")
            require_signing(target, signing)
            schema = stored_schemas(target)
            if schema != prior["schema"]:
                raise RuntimeError("Schema or SQLite dependency change needs the protected manual release")
            if self.rollback.exists():
                bundle_hash(self.rollback)
            if running() or bundle_hash(self.app) != prior["digest"]:
                raise RuntimeError("Quit mux and pause its helper before adopting Developer ID")
            candidate = {"ref": ref, "digest": digest, "schema": schema, "signing": signing}
            write_json(self.staged, candidate)
            atomic_file(self.state / "update-macos.py", pathlib.Path(__file__).read_bytes())
            journal = {"prior": prior, "new": candidate, "enrollment_from": current}
            write_json(self.transaction, journal)
        except BaseException:
            if not self.transaction.exists():
                self.staged.unlink(missing_ok=True)
                if target.exists():
                    shutil.rmtree(target)
            raise
        if running():
            raise RuntimeError("Quit mux and pause its helper before adopting Developer ID")
        exchange(self.app, target)
        self.reconcile(journal)

    def discard_stage(self):
        candidate = read_json(self.staged)
        if candidate:
            self.require_private(self.slots)
            stale = self.stage_path(candidate["ref"])
            if stale.exists():
                if bundle_hash(stale) != candidate["digest"]:
                    raise RuntimeError("Cannot discard an unrecognized staged bundle")
                shutil.rmtree(stale)
            self.staged.unlink()

    def request(self, source):
        settings = read_json(self.config)
        if not settings:
            raise RuntimeError("Configure the installed baseline first")
        repo = settings["repo"]
        if git(source, "rev-parse", "--path-format=absolute", "--git-common-dir") != git(
            repo, "rev-parse", "--path-format=absolute", "--git-common-dir"
        ):
            raise RuntimeError("Promotion must use a checkout of the configured repository")
        if git(source, "status", "--porcelain"):
            raise RuntimeError("Promotion requires a clean reviewed checkout")
        ref = git(source, "rev-parse", "--verify", "HEAD")
        if signed(ref, repo) != settings["fingerprint"]:
            raise RuntimeError("Release signer differs from the installed baseline")
        old = git(repo, "rev-parse", "--verify", REF)
        if command("/usr/bin/git", "-C", repo, "merge-base", "--is-ancestor", old, ref, check=False).returncode:
            raise RuntimeError("The reviewed release must descend from the current release ref")
        git(repo, "update-ref", REF, ref, old)
        self.failed.unlink(missing_ok=True)
        atomic_file(self.pending, (ref + "\n").encode())
        self.record(f"Requested reviewed release {ref}")

    @staticmethod
    def require_compatible_source(repo, prior, ref):
        ancestry = command("/usr/bin/git", "-C", repo, "merge-base", "--is-ancestor", prior, ref, check=False)
        if ancestry.returncode != 0:
            raise RuntimeError("The local release must descend from the installed release")
        diff = command("/usr/bin/git", "-C", repo, "diff", "--quiet", prior, ref, "--", *MIGRATIONS, check=False)
        if diff.returncode != 0:
            raise RuntimeError("Migration definition change requires protected manual release and rebaseline")

    def build(self, repo, ref, target, signing):
        self.record(f"Building {ref}")
        with tempfile.TemporaryDirectory(prefix="mux-desktop-build-") as directory, self.log.open("a") as log:
            checkout = pathlib.Path(directory) / "source"
            git(repo, "worktree", "add", "--detach", str(checkout), ref)
            try:
                command(checkout / "deliverable/scripts/build-macos.sh", cwd=checkout, capture=False, log=log)
                app = checkout / BUNDLE
                if signing:
                    signer = checkout / "deliverable/scripts/sign-macos-developer-id.sh"
                    if not signer.is_file():
                        raise RuntimeError("This release lacks the Developer ID signing script")
                    command(signer, app, cwd=checkout, capture=False, log=log, env=local_signing_environment(signing))
                require_signing(app, signing)
                command("/usr/bin/python3", checkout / "deliverable/scripts/smoke-macos.py", app, capture=False, log=log)
                digest = verified_release(app, ref)
                command("/usr/bin/ditto", app, target)
                if bundle_hash(target) != digest:
                    raise RuntimeError("Staged bundle differs from the verified build")
                return digest
            finally:
                # This worktree is private scratch. Generated files are ignored.
                git(repo, "worktree", "remove", "--force", str(checkout))

    def reconcile(self, journal):
        prior, new = journal["prior"], journal["new"]
        target = self.stage_path(new["ref"])
        installed = bundle_hash(self.app)
        if installed == prior["digest"] and target.exists() and bundle_hash(target) == new["digest"]:
            # Enrollment is explicit. A regular update may retry its verified stage.
            if "enrollment_from" in journal:
                self.discard_stage()
            self.transaction.unlink()
            return
        if installed != new["digest"]:
            raise RuntimeError("An unfinished update needs operator review before another swap")
        if not self.rollback.exists() or bundle_hash(self.rollback) != prior["digest"]:
            if not target.exists() or bundle_hash(target) != prior["digest"]:
                raise RuntimeError("Cannot locate the previous verified app after the swap")
            if self.rollback.exists():
                exchange(target, self.rollback)
            else:
                target.rename(self.rollback)
        if "enrollment_from" in journal:
            repo = read_json(self.config)["repo"]
            current = git(repo, "rev-parse", "--verify", REF)
            if current != new["ref"]:
                if current != journal["enrollment_from"]:
                    raise RuntimeError("Release ref changed during Developer ID enrollment")
                git(repo, "update-ref", REF, new["ref"], current)
            atomic_file(self.pending, (new["ref"] + "\n").encode())
            self.failed.unlink(missing_ok=True)
        write_json(self.receipt, new)
        self.staged.unlink(missing_ok=True)
        if target.exists():
            shutil.rmtree(target)
        self.transaction.unlink()
        self.record(f"Installed {new['ref']}; previous bundle retained at {self.rollback}")

    def run(self):
        settings, installed = read_json(self.config), read_json(self.receipt)
        if not settings or not installed or not self.pending.exists():
            return
        journal = read_json(self.transaction)
        if journal:
            self.require_private(self.slots)
            self.reconcile(journal)
            installed = read_json(self.receipt)
        repo = settings["repo"]
        # The ref is authoritative. The request file only wakes launchd, so a crash
        # between updating the ref and touching the file doesn't lose a promotion.
        ref = git(repo, "rev-parse", "--verify", REF)
        if ref == installed["ref"] or (read_json(self.failed) or {}).get("ref") == ref:
            return
        try:
            target = self.stage_path(ref)
            if signed(ref, repo) != settings["fingerprint"]:
                raise RuntimeError("The local release ref does not match the approved signer")
            self.require_compatible_source(repo, installed["ref"], ref)
            if bundle_hash(self.app) != installed["digest"]:
                raise RuntimeError("The installed bundle changed outside the updater")
            signing = installed.get("signing")
            require_signing(self.app, signing)
            self.slots.mkdir(mode=0o700, exist_ok=True)
            self.require_private(self.slots)
            candidate = read_json(self.staged)
            if candidate and candidate["ref"] != ref:
                self.discard_stage()
                candidate = None
            if not candidate:
                # A partial copy from a failed attempt is private updater scratch.
                if target.exists():
                    shutil.rmtree(target)
                digest = self.build(repo, ref, target, signing)
                candidate = {"ref": ref, "digest": digest, "schema": stored_schemas(target), "signing": signing}
                write_json(self.staged, candidate)
            if candidate.get("signing") != signing:
                raise RuntimeError("The staged signing identity differs from the installed baseline")
            if candidate["schema"] != installed["schema"]:
                raise RuntimeError("SQLite dependency or probed database schema changed; protected manual release required")
            if running():
                return
            if bundle_hash(target) != candidate["digest"]:
                raise RuntimeError("The staged bundle changed after verification")
            require_signing(target, signing)
            if bundle_hash(self.app) != installed["digest"]:
                raise RuntimeError("The installed bundle changed while the candidate was building")
            if self.rollback.exists():
                bundle_hash(self.rollback)
            journal = {"prior": installed, "new": candidate}
            write_json(self.transaction, journal)
            if running():
                self.transaction.unlink()
                return
            exchange(self.app, target)
            self.reconcile(journal)
        except (OSError, RuntimeError, subprocess.SubprocessError, sqlite3.Error, ValueError) as error:
            if not self.transaction.exists():
                write_json(self.failed, {"ref": ref})
            self.record(f"Release {ref} held: {error}")


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = parser.add_subparsers(dest="action", required=True)
    setup = sub.add_parser("configure")
    setup.add_argument("revision")
    setup.add_argument("artifact", type=pathlib.Path)
    adopt = sub.add_parser("adopt-developer-id")
    adopt.add_argument("revision")
    adopt.add_argument("artifact", type=pathlib.Path)
    sub.add_parser("request")
    sub.add_parser("run")
    args = parser.parse_args()
    os.umask(0o077)
    home = pathlib.Path.home()
    updater = Updater(home / "Library/Application Support/mux-desktop-updater", pathlib.Path("/Applications/mux.app"))
    try:
        with updater.locked():
            if args.action == "run":
                updater.run()
            else:
                repo = pathlib.Path(git(pathlib.Path.cwd(), "rev-parse", "--show-toplevel"))
                if args.action == "configure":
                    updater.configure(repo, args.revision, args.artifact.resolve(), home / "Library/LaunchAgents")
                elif args.action == "adopt-developer-id":
                    updater.adopt_developer_id(repo, args.revision, args.artifact.resolve())
                else:
                    updater.request(repo)
    except BlockingIOError:
        if args.action != "run":
            parser.exit(1, "A local update is in progress. Retry after it finishes.\n")
    except (OSError, RuntimeError, subprocess.SubprocessError, sqlite3.Error, ValueError) as error:
        parser.exit(1, f"mux update: {error}\n")


if __name__ == "__main__":
    main()
