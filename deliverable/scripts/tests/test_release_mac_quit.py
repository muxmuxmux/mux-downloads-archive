"""Mac release quit handling. No processes are started: run, ps and open are fakes."""

from pathlib import Path
import importlib.util
import subprocess
import unittest

SCRIPT = Path(__file__).resolve().parents[1] / "release-mac" / "app_quit.py"
spec = importlib.util.spec_from_file_location("app_quit", SCRIPT)
app_quit = importlib.util.module_from_spec(spec)
spec.loader.exec_module(app_quit)


class FakeMac:
    def __init__(self, procs, quits_after=None):
        self.procs = dict(procs)
        self.now = 0.0
        self.quits_after = quits_after
        self.opened = 0
        self.commands = []

    def clock(self):
        return self.now

    def sleep(self, seconds):
        self.now += seconds
        if self.quits_after is not None and self.now >= self.quits_after:
            self.procs = {pid: name for pid, name in self.procs.items() if name != "mux"}

    def run(self, *args, timeout):
        self.commands.append((args, timeout))

    def installed_procs(self):
        return dict(self.procs)

    def open_app(self):
        self.opened += 1
        self.procs[999] = "mux"

    def quit(self, limit=60):
        app_quit.quit_app(self.run, self.installed_procs, self.open_app, limit, self.clock, self.sleep)


class QuitAppTest(unittest.TestCase):
    def test_prompt_quit_returns_without_reopening(self):
        mac = FakeMac({1: "mux", 2: "mux-host"}, quits_after=1)
        mac.quit()
        self.assertNotIn("mux", mac.procs.values())
        self.assertEqual(mac.opened, 0)
        self.assertEqual(mac.commands, [(("/bin/kill", "-TERM", "1"), 10)])

    def test_slow_quit_within_sixty_seconds_is_accepted(self):
        mac = FakeMac({1: "mux", 2: "mux-host"}, quits_after=40)
        mac.quit()
        self.assertEqual(mac.opened, 0)

    def test_only_the_window_process_is_signalled(self):
        mac = FakeMac({1: "mux", 2: "mux-host", 3: "mux-auth"}, quits_after=1)
        mac.quit()
        self.assertEqual([c[0] for c in mac.commands], [("/bin/kill", "-TERM", "1")])
        self.assertIn("mux-host", mac.procs.values())

    def test_app_that_never_quits_stops_the_release_with_the_app_open(self):
        mac = FakeMac({1: "mux", 2: "mux-host"})
        with self.assertRaisesRegex(RuntimeError, "did not quit"):
            mac.quit()
        self.assertIn("mux", mac.procs.values())
        self.assertEqual(mac.opened, 0)

    def test_not_running_app_is_left_alone(self):
        mac = FakeMac({2: "mux-host"})
        mac.quit()
        self.assertEqual(mac.commands, [])
        self.assertEqual(mac.opened, 0)


class EnsureUiTest(unittest.TestCase):
    def test_reopens_when_only_the_host_is_left(self):
        mac = FakeMac({2: "mux-host"})
        self.assertTrue(app_quit.ensure_ui(mac.installed_procs, mac.open_app))
        self.assertEqual(mac.opened, 1)

    def test_reopens_when_nothing_runs(self):
        mac = FakeMac({})
        self.assertTrue(app_quit.ensure_ui(mac.installed_procs, mac.open_app))

    def test_leaves_a_running_app(self):
        mac = FakeMac({1: "mux", 2: "mux-host"})
        self.assertFalse(app_quit.ensure_ui(mac.installed_procs, mac.open_app))
        self.assertEqual(mac.opened, 0)


if __name__ == "__main__":
    unittest.main()
