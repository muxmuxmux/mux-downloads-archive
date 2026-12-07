"""Protected Mac release helpers on temporary files. No mux process, Store or network is used."""

from pathlib import Path
import importlib.util
import os
import sqlite3
import tempfile
import unittest

SCRIPT = Path(__file__).resolve().parents[1] / "release-mac" / "protected_helpers.py"
umask = os.umask(0o022)
os.umask(umask)
spec = importlib.util.spec_from_file_location("protected_helpers", SCRIPT)
helpers = importlib.util.module_from_spec(spec)
spec.loader.exec_module(helpers)
os.umask(umask)


class FreezeStateTest(unittest.TestCase):
    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.root = Path(scratch.name)
        (self.root / "files").mkdir()
        (self.root / "files" / "most.db").write_bytes(b"store")
        (self.root / "files" / "most.db-wal").write_bytes(b"wal")
        os.symlink("most.db", self.root / "files" / "link")

    def test_identical_trees_match_and_record_every_entry(self):
        first = helpers.freeze_state(self.root)
        self.assertEqual(first, helpers.freeze_state(self.root))
        self.assertEqual(set(first), {"files", "files/most.db", "files/most.db-wal", "files/link"})
        self.assertEqual(first["files/link"][0], "link")

    def test_a_changed_sidecar_is_detected(self):
        before = helpers.freeze_state(self.root)
        (self.root / "files" / "most.db-wal").write_bytes(b"wal2")
        self.assertNotEqual(before, helpers.freeze_state(self.root))

    def test_a_new_file_is_detected(self):
        before = helpers.freeze_state(self.root)
        (self.root / "files" / "most.db-shm").write_bytes(b"")
        self.assertNotEqual(before, helpers.freeze_state(self.root))


class StoreReadTest(unittest.TestCase):
    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.db = Path(scratch.name) / "most.db"
        with sqlite3.connect(self.db) as db:
            db.execute("CREATE TABLE t (a, b)")
            db.executemany("INSERT INTO t VALUES (?, ?)", [(1, "x"), (2, "y")])

    def test_read_only_connection_refuses_writes(self):
        with helpers.ro(self.db) as db:
            self.assertEqual(db.execute("SELECT count(*) FROM t").fetchone(), (2,))
            with self.assertRaises(sqlite3.OperationalError):
                db.execute("INSERT INTO t VALUES (3, 'z')")

    def test_row_digest_is_stable_and_sensitive(self):
        with helpers.ro(self.db) as db:
            first = helpers.dump_rows(db, "SELECT * FROM t ORDER BY 1")
            self.assertEqual(first, helpers.dump_rows(db, "SELECT * FROM t ORDER BY 1"))
            self.assertEqual(first[0], 2)
        with sqlite3.connect(self.db) as db:
            db.execute("UPDATE t SET b='changed' WHERE a=2")
        with helpers.ro(self.db) as db:
            self.assertNotEqual(first, helpers.dump_rows(db, "SELECT * FROM t ORDER BY 1"))


class WaitOutTest(unittest.TestCase):
    def test_returns_once_the_condition_clears(self):
        calls = iter([True, True, False])
        helpers.wait_out(lambda: next(calls), "test", limit=5)

    def test_times_out_with_the_label(self):
        with self.assertRaisesRegex(RuntimeError, "Timed out waiting for stuck"):
            helpers.wait_out(lambda: True, "stuck", limit=0.2)


class PathsTest(unittest.TestCase):
    def test_locations_are_derived_from_home_and_uid(self):
        self.assertEqual(helpers.DATA, Path.home() / "Library/Application Support/mux")
        self.assertEqual(helpers.UPDATER, Path.home() / "Library/Application Support/mux-desktop-updater")
        self.assertIn(str(os.getuid()), str(helpers.SOCK))


if __name__ == "__main__":
    unittest.main()
