"""Handset release idle-gate query fixtures. No device, credentials, or network."""

from pathlib import Path
import re
import sqlite3
import time
import unittest

PROBE = Path(__file__).resolve().parents[1] / "release-handset" / "MuxReleaseState.java"
SQL = re.search(r'UNSETTLED_SENDS = """\n(.*?)"""', PROBE.read_text(), re.S).group(1)


class UnsettledSendsTest(unittest.TestCase):
    def setUp(self):
        self.db = sqlite3.connect(":memory:")
        self.db.executescript("""
            CREATE TABLE most_blast_recipient (id INTEGER PRIMARY KEY, conversation_id INTEGER NOT NULL,
                network TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, item_native_id TEXT NOT NULL DEFAULT '');
            CREATE TABLE most_blast_route (recipient_id INTEGER NOT NULL, account_id TEXT NOT NULL);
            CREATE TABLE most_item (native_id TEXT, conversation_id INTEGER, account_id TEXT, send_status TEXT);
            CREATE TABLE most_scheduled_send (status TEXT NOT NULL, error TEXT, due_ts INTEGER NOT NULL);
        """)
        self.next_id = 0

    def unsettled(self):
        return self.db.execute(SQL).fetchone()[0]

    def recipient(self, status, items=(), network="localsend"):
        self.next_id += 1
        rid, native = self.next_id, f"n{self.next_id}" if items else ""
        self.db.execute("INSERT INTO most_blast_recipient VALUES (?,?,?,?,?)", (rid, 7, network, status, native))
        self.db.execute("INSERT INTO most_blast_route VALUES (?, 'acct')", (rid,))
        for send_status in items:
            self.db.execute("INSERT INTO most_item VALUES (?,?,?,?)", (native, 7, "acct", send_status))

    def test_active_blast_rows_hold_the_gate(self):
        for status in ("queued", "waiting", "sending"):
            self.recipient(status)
        self.assertEqual(self.unsettled(), 3)

    def test_terminal_uncertain_route_does_not_hold_the_gate(self):
        self.recipient("accepted", ["uncertain"])
        self.recipient("accepted", ["uncertain"], network="whatsapp")
        self.assertEqual(self.unsettled(), 0)

    def test_settled_route_does_not_hold_the_gate(self):
        for status in ("sent", "delivered", "read", "failed"):
            self.recipient("accepted", [status])
        self.assertEqual(self.unsettled(), 0)

    def test_unconfirmed_routes_still_hold_the_gate(self):
        self.recipient("accepted", ["pending"])
        self.recipient("accepted", [])
        self.recipient("accepted", ["uncertain", "uncertain"])
        self.assertEqual(self.unsettled(), 3)

    def test_still_sending_uncertain_row_holds_the_gate(self):
        self.recipient("sending", ["uncertain"])
        self.assertEqual(self.unsettled(), 1)

    def test_due_scheduled_send_holds_the_gate(self):
        now_ms = int(time.time() * 1000)
        self.db.executemany("INSERT INTO most_scheduled_send VALUES (?,?,?)", [
            ("pending", "", now_ms), ("sending", "", now_ms + 10**9),
            ("pending", "", now_ms + 10**9), ("uncertain", "", now_ms)])
        self.assertEqual(self.unsettled(), 2)


if __name__ == "__main__":
    unittest.main()
