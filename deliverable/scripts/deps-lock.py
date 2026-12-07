#!/usr/bin/env python3
"""Keep deps.lock's Go module pins in step with core/go.mod, for bump-release.sh.

deps.lock is curated: its comments, order and layout are written by hand. A bump only moves pins,
so this rewrites a module line only when go.mod now selects another version for it, and keeps
every other line (comments, fork replaces, the native section) byte for byte.

A module line has one of these shapes, each "<version> <git commit> <repository>" after the module:
  <module> <version> ...                    go.mod requires <module>, or replaces it (the repository
                                            names the fork), or <module> is a replace's fork path
  <module> => <fork> <version> ...          go.mod has "replace <module> => <fork> <version>"
Every versioned replace directive in go.mod must appear in deps.lock, so a fork pin cannot be lost.

Usage:
  deps-lock.py update --gomod core/go.mod --lock deps.lock [--release-set TAG] [--go-version go1.x]
  deps-lock.py fork-of --gomod core/go.mod <module>    prints the fork path replacing <module>, if any
"""

import argparse
import json
import re
import subprocess
import sys
from pathlib import Path

NATIVE_MARKER = "# ---- native (kept by bump-release.sh) ----"
FIELDS = re.compile(r"^(?P<module>\S+(?:\s+=>\s+(?P<fork>\S+))?)(?P<s1>\s+)(?P<version>\S+)"
                    r"(?P<s2>\s+)(?P<commit>\S+)(?P<s3>\s+)(?P<url>\S+)(?P<rest>.*)$")


class LockError(Exception):
    pass


def parse_gomod(text):
    """Returns ({module: version} required, {module: (fork, version)} replaced)."""
    requires, replaces = {}, {}
    block = None
    for raw in text.splitlines():
        line = raw.split("//", 1)[0].strip()
        if not line:
            continue
        if block:
            if line == ")":
                block = None
                continue
            directive, body = block, line
        else:
            word, _, body = line.partition(" ")
            if word not in ("require", "replace"):
                continue
            if body.strip() == "(":
                block = word
                continue
            directive = word
        body = body.strip()
        if directive == "require":
            parts = body.split()
            if len(parts) >= 2:
                requires[parts[0]] = parts[1]
        else:
            left, _, right = body.partition("=>")
            left, right = left.split(), right.split()
            if len(right) == 2:  # local directory replaces carry no version and no pin
                replaces[left[0]] = (right[0], right[1])
    return requires, replaces


def go_resolve(gomod_dir):
    """Resolver backed by the Go module proxy: (path, version) -> (version, commit, repository)."""
    def resolve(path, version):
        out = subprocess.run(["go", "mod", "download", "-json", f"{path}@{version}"], cwd=gomod_dir,
                             check=True, capture_output=True, text=True).stdout
        info = json.loads(out)
        origin = info.get("Origin") or {}
        return info["Version"], origin.get("Hash", "?"), origin.get("URL", "?").removesuffix(".git")
    return resolve


def _respace(sep, old, new):
    """Keep the next column where it was when a field changes length."""
    return " " * max(2, len(sep) + len(old) - len(new)) if len(sep) > 1 else sep


def update(lock_text, gomod_text, resolve, release_set=None, go_version=None, warn=None):
    requires, replaces = parse_gomod(gomod_text)
    fork_of = {fork: module for module, (fork, _) in replaces.items()}
    recorded = set()
    old_release_set = None
    out = []
    lines = lock_text.split("\n")
    native = False
    for line in lines:
        if line == NATIVE_MARKER:
            native = True
        if native or not line.strip():
            out.append(line)
            continue
        if line.startswith("#"):
            m = re.match(r"^# release_set: (\S+)$", line)
            if m and release_set:
                old_release_set = m.group(1)
                line = f"# release_set: {release_set}"
            elif line.startswith("# Toolchain") and go_version:
                line = re.sub(r"\bgo\d+(?:\.\d+)+", go_version, line, count=1)
            out.append(line)
            continue
        m = FIELDS.match(line)
        if not m:
            raise LockError(f"deps.lock line is not '<module> <version> <commit> <repository>': {line}")
        module = m.group("module").split()[0]
        if m.group("fork"):
            if module not in replaces:
                raise LockError(f"deps.lock records replace {module} => {m.group('fork')}; core/go.mod has none")
            path, version = replaces[module]
            recorded.add(module)
        elif module in replaces:
            path, version = replaces[module]
            recorded.add(module)
        elif module in fork_of:
            path, version = module, replaces[fork_of[module]][1]
            recorded.add(fork_of[module])
        elif module in requires:
            path, version = module, requires[module]
        else:
            raise LockError(f"deps.lock pins {module}; core/go.mod neither requires nor replaces it")
        if version == m.group("version") and (not m.group("fork") or path == m.group("fork")):
            out.append(line)
            continue
        new_version, commit, url = resolve(path, version)
        head = m.group("module")
        if m.group("fork") and path != m.group("fork"):
            head = f"{module} => {path}"
        out.append(head + _respace(m.group("s1"), m.group("module"), head) + new_version
                   + _respace(m.group("s2"), m.group("version"), new_version) + commit
                   + m.group("s3") + url + m.group("rest"))
    missing = sorted(set(replaces) - recorded)
    if missing:
        raise LockError("core/go.mod replaces modules deps.lock does not record: "
                        + ", ".join(f"{m} => {replaces[m][0]} {replaces[m][1]}" for m in missing))
    if warn and old_release_set and old_release_set != release_set:
        for line in out:
            if line.startswith("#") and old_release_set in line and not line.startswith("# release_set:"):
                warn(f"deps.lock comment still names {old_release_set}: {line}")
        if NATIVE_MARKER in out:
            warn(f"review the native section's notes for {old_release_set}")
    return "\n".join(out)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = parser.add_subparsers(dest="command", required=True)
    up = sub.add_parser("update")
    up.add_argument("--gomod", type=Path, required=True)
    up.add_argument("--lock", type=Path, required=True)
    up.add_argument("--release-set")
    up.add_argument("--go-version")
    fork = sub.add_parser("fork-of")
    fork.add_argument("--gomod", type=Path, required=True)
    fork.add_argument("module")
    args = parser.parse_args(argv)
    gomod_text = args.gomod.read_text()
    if args.command == "fork-of":
        replaced = parse_gomod(gomod_text)[1].get(args.module)
        if replaced:
            print(replaced[0])
        return 0
    try:
        text = update(args.lock.read_text(), gomod_text, go_resolve(args.gomod.resolve().parent),
                      args.release_set, args.go_version, warn=lambda msg: print(msg, file=sys.stderr))
    except LockError as err:
        print(f"deps-lock.py: {err}", file=sys.stderr)
        return 1
    args.lock.write_text(text)
    return 0


if __name__ == "__main__":
    sys.exit(main())
