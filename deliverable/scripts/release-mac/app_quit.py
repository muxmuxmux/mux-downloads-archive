"""Quit the mux desktop app for a protected Mac release without leaving it closed.

The release maintenance script stops mux before it copies the Store. A slow quit must not leave
the Mac without its app: whenever the quit does not finish in time, or a later step fails while
the app is closed, the app is reopened before the error propagates.
"""

import subprocess
import time

QUIT_SECONDS = 60
UI = "mux"


def wait_until(done, limit, clock=time.monotonic, sleep=time.sleep):
    """Return True once done() is true, False when limit seconds pass first."""
    deadline = clock() + limit
    while not done():
        if clock() >= deadline:
            return False
        sleep(0.15)
    return True


def ensure_ui(installed_procs, open_app):
    """Reopen the app when its UI process is not running. Returns True when it reopened it."""
    if UI in installed_procs().values():
        return False
    open_app()
    return True


def quit_app(run, installed_procs, open_app, limit=QUIT_SECONDS, clock=time.monotonic, sleep=time.sleep):
    """Ask the app window process to exit by PID and wait for it.

    On timeout the app is reopened when its UI is gone, and RuntimeError is raised, so the
    release stops with the app usable either way.
    """
    ui = [pid for pid, name in installed_procs().items() if name == UI]
    if not ui:
        return
    # Signal the window process by PID. The helper shares the app's bundle ID and runs its own
    # NSApplication, so a quit Apple Event addressed to the bundle ID could reach the helper instead.
    for pid in ui:
        try:
            run("/bin/kill", "-TERM", str(pid), timeout=10)
        except subprocess.CalledProcessError:
            pass
    if wait_until(lambda: UI not in installed_procs().values(), limit, clock, sleep):
        return
    ensure_ui(installed_procs, open_app)
    raise RuntimeError(f"mux did not quit within {limit} seconds; release stopped with the app open")
