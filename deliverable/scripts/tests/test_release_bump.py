"""deps.lock regeneration for bump-release.sh. No Go toolchain, credentials, or network."""

from pathlib import Path
import os
import runpy
import subprocess
import sys
import tempfile
import textwrap
import unittest


SCRIPTS = Path(__file__).resolve().parents[1]
SCRIPT = SCRIPTS / "deps-lock.py"
DELIVERABLE = SCRIPTS.parent

GOMOD = textwrap.dedent("""\
    module most/core

    go 1.27.3

    require (
    \tgithub.com/beeper/line v0.0.0-20261119170508-1941271aac93
    \tgithub.com/bwmarrin/discordgo v0.27.0
    \tgithub.com/slack-go/slack v0.24.0
    \tgo.mau.fi/mautrix-discord v0.7.6-0.20261123104031-c0ade76546d2
    \tgo.mau.fi/mautrix-linkedin v0.2612.0
    \tgo.mau.fi/mautrix-meta v0.2612.0
    \tgo.mau.fi/mautrix-signal v0.2611.0
    \tgo.mau.fi/mautrix-slack v0.2611.0
    \tgo.mau.fi/mautrix-telegram v0.2611.0
    \tgo.mau.fi/mautrix-twitter v0.2609.1-0.20261120142329-e388dd1f370c
    \tgo.mau.fi/mautrix-whatsapp v0.2612.0
    \tmaunium.net/go/mautrix v0.34.0
    )

    require github.com/imroc/req/v3 v3.57.0 // indirect

    replace github.com/imroc/req/v3 => github.com/beeper/req/v3 v3.0.0-20260925135712-b49593750e56

    replace github.com/slack-go/slack => github.com/muxmuxmux/slackgo v0.0.0-20261201170328-18ab758d3203

    replace github.com/bwmarrin/discordgo => github.com/muxmuxmux/discordgo v0.0.0-20261201171334-6a7fc374189c

    replace (
    \tgithub.com/beeper/line => github.com/muxmuxmux/line v0.0.0-20261201170412-2734316a9881
    \tgo.mau.fi/mautrix-slack => github.com/muxmuxmux/slack v0.2611.1-0.20261201170410-4347874199fe // RTM
    \tgo.mau.fi/mautrix-telegram => github.com/muxmuxmux/telegram v0.2611.1-0.20261201170310-040aaeed0319
    \tgo.mau.fi/mautrix-signal => github.com/muxmuxmux/signal v0.2611.1-0.20261201170552-7bc611bf016e
    )

    replace go.mau.fi/mautrix-linkedin => github.com/muxmuxmux/linkedin v0.2611.1-0.20261202021506-faec9c5ce98f

    replace go.mau.fi/mautrix-meta => github.com/muxmuxmux/meta v0.2611.1-0.20261202021752-3fb133caa07d

    replace go.mau.fi/mautrix-twitter => github.com/muxmuxmux/twitter v0.2609.1-0.20261202021546-e0dedb7584bb

    replace example.com/local => ../local
    """)

# Every line that records a muxmuxmux fork, in each shape deps.lock uses for one.
FORK_LINES = [
    "github.com/muxmuxmux/telegram  v0.2611.1-0.20261201170310-040aaeed0319  040aaeed0319ac21e5277e5921f8436f1f4f44e4  https://github.com/muxmuxmux/telegram",
    "go.mau.fi/mautrix-meta => github.com/muxmuxmux/meta v0.2611.1-0.20261202021752-3fb133caa07d  3fb133caa07d10b275a980ceb551f8b2a8f171f2  https://github.com/muxmuxmux/meta",
    "go.mau.fi/mautrix-linkedin => github.com/muxmuxmux/linkedin v0.2611.1-0.20261202021506-faec9c5ce98f  faec9c5ce98fe3b37a0c2482ce7cb5048a6fdf52  https://github.com/muxmuxmux/linkedin",
    "go.mau.fi/mautrix-slack => github.com/muxmuxmux/slack v0.2611.1-0.20261201170410-4347874199fe  4347874199fe5e8b5e6ca75d8aea235b3a8e593c  https://github.com/muxmuxmux/slack",
    "go.mau.fi/mautrix-signal     v0.2611.1-0.20261201170552-7bc611bf016e  7bc611bf016e0089c2ad9f3895c6a24d116c0334  https://github.com/muxmuxmux/signal",
    "github.com/slack-go/slack => github.com/muxmuxmux/slackgo v0.0.0-20261201170328-18ab758d3203  18ab758d320331ddba688b80bb0cad5d48a91e54  https://github.com/muxmuxmux/slackgo",
    "github.com/bwmarrin/discordgo => github.com/muxmuxmux/discordgo v0.0.0-20261201171334-6a7fc374189c  6a7fc374189c23758f5c7d56bb860481ba03956f  https://github.com/muxmuxmux/discordgo",
    "go.mau.fi/mautrix-twitter => github.com/muxmuxmux/twitter v0.2609.1-0.20261202021546-e0dedb7584bb  e0dedb7584bba3c3ffdbd78c56d9a77e17d3bf07  https://github.com/muxmuxmux/twitter",
    "github.com/muxmuxmux/line  v0.0.0-20261201170412-2734316a9881  2734316a9881172a822536227ced07de700572d7  https://github.com/muxmuxmux/line",
]

NATIVE = textwrap.dedent("""\
    # ---- native (kept by bump-release.sh) ----
    github.com/signalapp/libsignal  v0.106.1  904c8dc8216073b078a5f2f5090e3da8382e6a92  https://github.com/signalapp/libsignal
    github.com/ergochat/irc-go  v0.7.0  d7165282e8200220568bbab8ec3bb9b445ebaeb3  https://github.com/ergochat/irc-go
    """)

LOCK = "\n".join([
    "# most deps.lock: the pinned upstream mautrix release set (architecture.md).",
    "#",
    "# release_set: v0.2611.0",
    "# format: <module> <version> <git commit> <repository>",
    "",
    "go.mau.fi/mautrix-whatsapp   v0.2611.0  64e67416013b475d29e80e0a736d2b9afeb6e8cc  https://github.com/mautrix/whatsapp",
    "# Telegram story updates forked from mautrix/telegram 8d85e547208fcdeae47b08f57bca0a7c8cf910af.",
    FORK_LINES[0],
    "# Diagnostic fork of 16f0987cee69791c0da6ccb4387b34a1a954a540.",
    FORK_LINES[1],
    "# Member headline and pronouns on ghost profiles, forked from mautrix/linkedin v0.2611.0.",
    FORK_LINES[2],
    "# Slack RTM status observer, forked from mautrix/slack 2a84859bad1d4486069795b3e75b83f5859db6ae.",
    FORK_LINES[3],
    "# Signal story callback fork based on upstream v0.2611.0.",
    FORK_LINES[4],
    "",
    "# Shared libraries resolved by that release set:",
    "maunium.net/go/mautrix       v0.33.0                             548c01e53afbe2d4a42cd3d2485b3a373f016ec2  https://github.com/mautrix/go",
    "",
    "# Replace directive required by mautrix-meta:",
    "github.com/imroc/req/v3 => github.com/beeper/req/v3 v3.0.0-20260925135712-b49593750e56  b49593750e568c42d33e2cec1de78f31efcca804  https://github.com/beeper/req",
    "",
    "# Slack RTM status field detection, forked from beeper/slackgo.",
    FORK_LINES[5],
    "",
    "# branch_pin: go.mau.fi/mautrix-discord megadiscord",
    "go.mau.fi/mautrix-discord  v0.7.6-0.20261123104031-c0ade76546d2  c0ade76546d261d7348195913ba9ae1e7773debc  https://github.com/mautrix/discord",
    "",
    "# mux Discord gateway fork adds an ordered observer.",
    FORK_LINES[6],
    "",
    "# branch_pin: go.mau.fi/mautrix-twitter main",
    "# Bio, location and verified mark on ghost profiles, forked from that main commit.",
    FORK_LINES[7],
    "",
    "# branch_pin: github.com/muxmuxmux/line stories/profile-status",
    FORK_LINES[8],
    "",
    "# Toolchain used for this build: go1.27.3, Android NDK 27.1.12297006, build tags goolm,sqlite_fts5.",
    "",
    NATIVE,
])

# What the fake Go module proxy knows: (path, version) -> (version, commit, repository).
PROXY = {
    ("go.mau.fi/mautrix-whatsapp", "v0.2612.0"): ("v0.2612.0", "a" * 40, "https://github.com/mautrix/whatsapp"),
    ("maunium.net/go/mautrix", "v0.34.0"): ("v0.34.0", "b" * 40, "https://github.com/mautrix/go"),
}


class DepsLockTest(unittest.TestCase):
    def setUp(self):
        self.module = runpy.run_path(str(SCRIPT))
        self.resolved = []

    def resolve(self, path, version):
        self.resolved.append((path, version))
        return PROXY[(path, version)]

    def bump(self, lock=LOCK, gomod=GOMOD, **kwargs):
        return self.module["update"](lock, gomod, self.resolve, **kwargs)

    def test_bump_keeps_every_fork_replace_line(self):
        warnings = []
        out = self.bump(release_set="v0.2612.0", go_version="go1.27.4", warn=warnings.append)
        lines = out.split("\n")
        for fork in FORK_LINES:
            self.assertIn(fork, lines)
        self.assertEqual(sum("muxmuxmux" in line and not line.startswith("#") for line in lines), len(FORK_LINES))
        self.assertEqual(sorted(self.resolved), sorted(PROXY))
        self.assertIn("go.mau.fi/mautrix-whatsapp   v0.2612.0  " + "a" * 40 + "  https://github.com/mautrix/whatsapp", lines)
        self.assertIn("maunium.net/go/mautrix       v0.34.0                             " + "b" * 40
                      + "  https://github.com/mautrix/go", lines)
        self.assertIn("# release_set: v0.2612.0", lines)
        self.assertIn("# Toolchain used for this build: go1.27.4, Android NDK 27.1.12297006, build tags goolm,sqlite_fts5.",
                      lines)
        self.assertTrue(out.endswith(NATIVE))
        self.assertTrue(any("v0.2611.0" in w for w in warnings))
        for comment in (line for line in LOCK.split("\n") if line.startswith("#") and "release_set" not in line
                        and not line.startswith("# Toolchain")):
            self.assertIn(comment, lines)

    def test_unchanged_pins_rewrite_nothing(self):
        gomod = GOMOD.replace("mautrix-whatsapp v0.2612.0", "mautrix-whatsapp v0.2611.0").replace(
            "mautrix v0.34.0", "mautrix v0.33.0")
        self.assertEqual(self.bump(gomod=gomod), LOCK)
        self.assertEqual(self.resolved, [])

    def test_moved_fork_commit_rewrites_only_that_fork(self):
        moved = "v0.2609.1-0.20261210000000-0123456789ab"
        gomod = GOMOD.replace("muxmuxmux/twitter v0.2609.1-0.20261202021546-e0dedb7584bb", "muxmuxmux/twitter " + moved)
        PROXY[("github.com/muxmuxmux/twitter", moved)] = (moved, "0123456789ab" + "c" * 28, "https://github.com/muxmuxmux/twitter")
        self.addCleanup(PROXY.pop, ("github.com/muxmuxmux/twitter", moved))
        lines = self.bump(gomod=gomod).split("\n")
        self.assertIn(f"go.mau.fi/mautrix-twitter => github.com/muxmuxmux/twitter {moved}  0123456789ab{'c' * 28}"
                      "  https://github.com/muxmuxmux/twitter", lines)
        for fork in FORK_LINES:
            if "muxmuxmux/twitter" not in fork:
                self.assertIn(fork, lines)

    def test_replace_missing_from_lock_fails(self):
        lock = LOCK.replace(FORK_LINES[2] + "\n", "")
        with self.assertRaisesRegex(self.module["LockError"], "go.mau.fi/mautrix-linkedin => github.com/muxmuxmux/linkedin"):
            self.bump(lock=lock)

    def test_lock_replace_missing_from_gomod_fails(self):
        gomod = GOMOD.replace("replace go.mau.fi/mautrix-meta", "// replace go.mau.fi/mautrix-meta")
        with self.assertRaisesRegex(self.module["LockError"], "go.mau.fi/mautrix-meta"):
            self.bump(gomod=gomod)

    def test_fork_of(self):
        requires, replaces = self.module["parse_gomod"](GOMOD)
        self.assertEqual(replaces["github.com/beeper/line"][0], "github.com/muxmuxmux/line")
        self.assertEqual(replaces["go.mau.fi/mautrix-twitter"][0], "github.com/muxmuxmux/twitter")
        self.assertNotIn("go.mau.fi/mautrix-discord", replaces)
        self.assertNotIn("example.com/local", replaces)
        self.assertEqual(requires["github.com/imroc/req/v3"], "v3.57.0")


class DepsLockCliTest(unittest.TestCase):
    """Runs the script as bump-release.sh does, with a fake `go` standing in for the module proxy."""

    def test_update_through_cli(self):
        with tempfile.TemporaryDirectory() as scratch:
            scratch = Path(scratch)
            (scratch / "core").mkdir()
            (scratch / "core" / "go.mod").write_text(GOMOD)
            (scratch / "deps.lock").write_text(LOCK)
            fake_go = scratch / "bin" / "go"
            fake_go.parent.mkdir()
            proxy = {f"{p}@{v}": {"Version": r[0], "Origin": {"Hash": r[1], "URL": r[2] + ".git"}}
                     for (p, v), r in PROXY.items()}
            fake_go.write_text(f"#!{sys.executable}\nimport json, sys\nprint(json.dumps({proxy!r}[sys.argv[-1]]))\n")
            fake_go.chmod(0o755)
            env = {**os.environ, "PATH": f"{fake_go.parent}{os.pathsep}{os.environ['PATH']}"}
            run = subprocess.run([sys.executable, "-I", str(SCRIPT), "update", "--gomod", "core/go.mod",
                                  "--lock", "deps.lock", "--release-set", "v0.2612.0"],
                                 cwd=scratch, env=env, capture_output=True, text=True)
            self.assertEqual(run.returncode, 0, run.stderr)
            lines = (scratch / "deps.lock").read_text().split("\n")
            for fork in FORK_LINES:
                self.assertIn(fork, lines)
            self.assertIn("go.mau.fi/mautrix-whatsapp   v0.2612.0  " + "a" * 40 + "  https://github.com/mautrix/whatsapp", lines)

            fork = subprocess.run([sys.executable, "-I", str(SCRIPT), "fork-of", "--gomod", "core/go.mod",
                                   "go.mau.fi/mautrix-twitter"], cwd=scratch, capture_output=True, text=True, check=True)
            self.assertEqual(fork.stdout, "github.com/muxmuxmux/twitter\n")
            upstream = subprocess.run([sys.executable, "-I", str(SCRIPT), "fork-of", "--gomod", "core/go.mod",
                                       "go.mau.fi/mautrix-discord"], cwd=scratch, capture_output=True, text=True, check=True)
            self.assertEqual(upstream.stdout, "")


class CommittedLockTest(unittest.TestCase):
    """The committed deps.lock records every replace in the committed go.mod at its pinned version."""

    def test_committed_lock_matches_gomod(self):
        module = runpy.run_path(str(SCRIPT))
        lock = (DELIVERABLE / "deps.lock").read_text()

        def resolve(path, version):
            self.fail(f"deps.lock does not record {path} {version} from core/go.mod")

        self.assertEqual(module["update"](lock, (DELIVERABLE / "core" / "go.mod").read_text(), resolve), lock)


if __name__ == "__main__":
    unittest.main()
