"""Keep mux from restarting on the phone while a release copies its protected cold snapshot.

A force-stopped app can be reopened by the user from the launcher, which writes to the Store and
spoils the byte-verified copy. Suspending the package blocks launcher starts (Android shows its
"app paused" notice) and defers the app's jobs and alarms without cancelling them. The hold always
lifts the suspension, also when the snapshot fails or the script is interrupted.
"""

import contextlib
import re


class HoldError(RuntimeError):
    pass


def suspended(adb, pkg):
    """True when the package is currently suspended for user 0."""
    out = adb("shell", "dumpsys", "package", pkg, timeout=30).stdout
    if isinstance(out, bytes):
        out = out.decode("utf-8", "replace")
    return any(line.strip().startswith("User 0:") and re.search(r"\bsuspended=true\b", line) for line in out.splitlines())


def release(adb, pkg):
    """Lift the suspension and verify it is gone. Safe to call when nothing is held."""
    adb("shell", "pm", "unsuspend", "--user", "0", pkg, timeout=30, check=False)
    if suspended(adb, pkg):
        raise HoldError(f"{pkg} is still suspended; run: adb shell pm unsuspend --user 0 {pkg}")


@contextlib.contextmanager
def hold(adb, pkg):
    """Suspend pkg for the duration of the block, and always unsuspend it afterwards."""
    if suspended(adb, pkg):
        raise HoldError(f"{pkg} is already suspended; refusing to take over an existing suspension")
    result = adb("shell", "pm", "suspend", "--user", "0", pkg, timeout=30, check=False)
    try:
        if result.returncode != 0 or not suspended(adb, pkg):
            raise HoldError(f"could not suspend {pkg} for the snapshot")
        yield
    finally:
        release(adb, pkg)
