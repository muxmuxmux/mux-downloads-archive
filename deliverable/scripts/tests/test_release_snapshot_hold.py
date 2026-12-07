"""Snapshot hold on a fake adb. No device is used."""

from pathlib import Path
from types import SimpleNamespace
import importlib.util
import unittest

SCRIPT = Path(__file__).resolve().parents[1] / "release-handset" / "snapshot_hold.py"
spec = importlib.util.spec_from_file_location("snapshot_hold", SCRIPT)
hold = importlib.util.module_from_spec(spec)
spec.loader.exec_module(hold)
PKG = "io.example.app"


class FakeAdb:
    def __init__(self, suspended=False, refuse_suspend=False, refuse_unsuspend=False):
        self.suspended = suspended
        self.refuse_suspend = refuse_suspend
        self.refuse_unsuspend = refuse_unsuspend
        self.calls = []

    def __call__(self, *args, timeout=None, check=True):
        self.calls.append(args)
        if args[:3] == ("shell", "dumpsys", "package"):
            return SimpleNamespace(returncode=0, stdout=f"  User 0: installed=true suspended={str(self.suspended).lower()}\n".encode())
        if args[:3] == ("shell", "pm", "suspend"):
            if self.refuse_suspend:
                return SimpleNamespace(returncode=1, stdout=b"")
            self.suspended = True
            return SimpleNamespace(returncode=0, stdout=b"")
        if args[:3] == ("shell", "pm", "unsuspend"):
            if not self.refuse_unsuspend:
                self.suspended = False
            return SimpleNamespace(returncode=0, stdout=b"")
        raise AssertionError(args)


class SnapshotHoldTest(unittest.TestCase):
    def test_suspends_during_the_block_and_releases_after(self):
        adb = FakeAdb()
        with hold.hold(adb, PKG):
            self.assertTrue(adb.suspended)
        self.assertFalse(adb.suspended)

    def test_releases_when_the_snapshot_fails(self):
        adb = FakeAdb()
        with self.assertRaises(RuntimeError):
            with hold.hold(adb, PKG):
                raise RuntimeError("Protected snapshot byte verification failed")
        self.assertFalse(adb.suspended)

    def test_releases_on_interrupt(self):
        adb = FakeAdb()
        with self.assertRaises(KeyboardInterrupt):
            with hold.hold(adb, PKG):
                raise KeyboardInterrupt
        self.assertFalse(adb.suspended)

    def test_refuses_an_existing_suspension_and_leaves_it(self):
        adb = FakeAdb(suspended=True)
        with self.assertRaisesRegex(hold.HoldError, "already suspended"):
            with hold.hold(adb, PKG):
                pass
        self.assertTrue(adb.suspended)
        self.assertNotIn(("shell", "pm", "unsuspend", "--user", "0", PKG), adb.calls)

    def test_failed_suspend_does_not_run_the_block(self):
        adb = FakeAdb(refuse_suspend=True)
        ran = []
        with self.assertRaisesRegex(hold.HoldError, "could not suspend"):
            with hold.hold(adb, PKG):
                ran.append(True)
        self.assertEqual(ran, [])
        self.assertFalse(adb.suspended)

    def test_a_stuck_suspension_is_reported_with_the_recovery_command(self):
        adb = FakeAdb(refuse_unsuspend=True)
        with self.assertRaisesRegex(hold.HoldError, "pm unsuspend --user 0 io.example.app"):
            with hold.hold(adb, PKG):
                pass

    def test_release_is_safe_when_nothing_is_held(self):
        adb = FakeAdb()
        hold.release(adb, PKG)
        self.assertFalse(adb.suspended)


if __name__ == "__main__":
    unittest.main()
