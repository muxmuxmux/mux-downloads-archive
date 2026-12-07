#!/usr/bin/env python3
"""Import a real encrypted portable archive into a disposable, already-running Mac library."""
import hashlib
import importlib.util
import json
import pathlib
import sqlite3
import subprocess
import sys
import tempfile
import time
import uuid

sys.dont_write_bytecode = True
spec = importlib.util.spec_from_file_location("mux_fixture", pathlib.Path(__file__).with_name("smoke-macos.py"))
fixture = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fixture)


def request(root, session, method, *, review=False, **fields):
    proc = subprocess.run(
        [fixture.HOST, "--archive-review-fixture" if review else "--archive-fixture", root, session],
        input=json.dumps({"method": method, **fields}), capture_output=True, text=True,
        timeout=60,
    )
    assert proc.returncode == 0, (method, proc.stderr)
    return [json.loads(line) for line in proc.stdout.splitlines()]


def reject(socket, method, **fields):
    with fixture.connect(socket, method, **fields) as conn, conn.makefile("rb") as incoming:
        result = json.loads(incoming.readline())
    assert not result["ok"], result
    return result["error"]


def start_empty(root):
    proc = fixture.start(root)
    fixture.call(root / "core.sock", "desktop.stop")
    assert proc.wait(timeout=15) == 0
    return root / "data/most.db"


def live_accounts(database):
    with sqlite3.connect(database) as db:
        return db.execute("SELECT id,kind,network,login_id FROM most_account ORDER BY id").fetchall()


def verify_window(root, archive_id):
    log = root / "archive-window.log"
    with log.open("w") as output:
        app = subprocess.Popen(
            [fixture.APP / "Contents/MacOS/mux", root / "core.sock", f"archive:{archive_id}"], stdout=output, stderr=output,
        )
        try:
            deadline = time.monotonic() + 30
            while time.monotonic() < deadline and app.poll() is None:
                if "Shared Core call: archive.current.items" in log.read_text():
                    break
                time.sleep(0.2)
            else:
                raise RuntimeError("The packaged window did not open imported history: " + log.read_text())
            time.sleep(1)
            script = """
                import CoreGraphics
                import Foundation
                let pid = Int(CommandLine.arguments[1])!
                let windows = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], 0)
                    as? [[String: Any]] ?? []
                if let window = windows.first(where: {
                    $0[kCGWindowOwnerPID as String] as? Int == pid &&
                    $0[kCGWindowLayer as String] as? Int == 0
                }), let id = window[kCGWindowNumber as String] as? Int { print(id) }
            """
            window = subprocess.run(["xcrun", "swift", "-e", script, str(app.pid)],
                capture_output=True, text=True, timeout=12, check=True).stdout.strip()
            assert window.isdecimal()
            screenshot = fixture.APP.parent / "imported-archive-smoke.png"
            subprocess.run(["/usr/sbin/screencapture", "-x", "-l", window, screenshot], timeout=12, check=True)
            assert screenshot.stat().st_size > 1000
            print(f"Packaged imported conversation: {screenshot}")
        finally:
            if app.poll() is None:
                app.terminate()
                app.wait(timeout=10)


with tempfile.TemporaryDirectory(prefix="mux-test.", dir="/private/tmp") as directory:
    root = pathlib.Path(directory)
    source = start_empty(root)
    fixture.seed(source)
    attachment = b"Historical attachment fixture"
    digest = hashlib.sha256(attachment).hexdigest()
    bucket = source.parent / "blobs" / digest[:2]
    bucket.mkdir(parents=True, exist_ok=True)
    (bucket / digest).write_bytes(attachment)
    with sqlite3.connect(source) as db:
        db.executescript("""
            INSERT INTO most_identity(id,network,native_id,display_name) VALUES(4,'imap','archive-alice','Alice from backup');
            INSERT INTO most_person(id,display_name) VALUES(5,'Alice from backup');
            INSERT INTO most_person_identity(person_id,identity_id,source) VALUES(5,4,'user');
            INSERT INTO most_identity_key(identity_id,type,value) VALUES(4,'email','fixture-person@example.com');
            UPDATE most_account SET login_id='fixture-login' WHERE id='imap:alice';
            UPDATE most_conversation SET title='Historical mail' WHERE id=1;
            UPDATE most_item SET sender_identity_id=4 WHERE conversation_id=1;
            INSERT INTO most_gphotos_photo(id,photo_key,title,taken_ts,updated_ts) VALUES(6,'snapshot-photo','Photo fixture',100,100);
            CREATE TABLE fixture_session(secret TEXT);
            INSERT INTO fixture_session VALUES('excluded-fixture-secret');
        """)
        db.execute("""INSERT INTO most_item(account_id,conversation_id,kind,native_id,ts,summary,blob_ref,sender_identity_id)
            VALUES('imap:alice',1,'message','fixture-old',1740000000000,'Saved archive text',?,4)""", ("mxc://most.local/" + digest,))
        db.execute("""INSERT INTO most_item(account_id,conversation_id,kind,native_id,ts,summary,send_status)
            VALUES('imap:alice',1,'message','fixture-pending',100,'Excluded outgoing draft','queued')""")
    source.parent.rename(root / "most")
    archive = root / "encrypted.mux"
    exported = request(root, str(uuid.uuid4()), "unified.write", name=archive.name, encrypted=True)[0]
    assert exported["ok"], exported
    code = exported["result"]["recoveryCode"]
    session = str(uuid.uuid4())
    assert request(root, session, "unified.stage", review=True, path=str(archive))[0]["error"] == "Backup recovery code required"
    staged = request(root, session, "unified.stage", review=True, path=str(archive), code=code, progress=True)
    assert len(staged) == 2 and staged[0]["event"] == "manifest" and staged[1]["ok"], staged
    review = staged[1]["result"]
    archive.unlink()  # The provider/source is no longer readable during preview or import.
    payload = {key: review[key] for key in ("stageToken", "bytes", "digest")}
    payload.update(review_id=session, encrypted=True, selection={"categories": ["contacts", "history"]})

    current = start_empty(root)
    fixture.seed(current)
    with sqlite3.connect(current) as db:
        db.executescript("""
            UPDATE most_account SET login_id='fixture-login' WHERE id='imap:alice';
            CREATE TRIGGER fail_archive_import BEFORE INSERT ON most_current_archive_item
            WHEN NEW.native_id='fixture-old' BEGIN SELECT RAISE(ABORT, 'synthetic rollback'); END;
        """)
    current_inode = current.stat().st_ino
    socket = root / "core.sock"
    proc = fixture.start(root)
    try:
        accounts_before = live_accounts(current)
        assert {row[0] for row in accounts_before} >= {"imap:alice", "imap:bob"}
        preview = fixture.call(socket, "desktop.archive.preview", **payload)
        assert (preview["contacts"], preview["conversations"], preview["items"], preview["attachments"]) == (1, 2, 3, 1), preview
        assert preview["unsupported"]["photos"] > 0 and preview["profile_id"] == "global", preview
        apply = dict(payload, profile_id=preview["active_profile"])
        assert "profile changed" in reject(socket, "desktop.archive.apply", **dict(apply, profile_id="everything"))
        reject(socket, "desktop.archive.apply", **dict(apply, digest="a" * 64))
        reject(socket, "desktop.archive.apply", **dict(apply, review_id=str(uuid.uuid4())))
        reject(socket, "unified.current_apply", **apply)
        reject(socket, "desktop.archive.apply", **apply)  # Transaction fails after entering history.
        assert fixture.call(socket, "archive.current.contacts", profile_id="global")["rows"] == []
        assert fixture.call(socket, "archive.current.conversations", profile_id="global")["rows"] == []
        with sqlite3.connect(current) as db:
            assert db.execute("SELECT count(*) FROM most_current_archive").fetchone() == (0,)
            db.execute("DROP TRIGGER fail_archive_import")
        contacts_only = fixture.call(socket, "desktop.archive.apply", **dict(apply, selection={"categories": ["contacts"]}))
        assert (contacts_only["contacts_added"], contacts_only["items_added"]) == (1, 0), contacts_only
        applied = fixture.call(socket, "desktop.archive.apply", **apply)
        assert (applied["contacts_added"], applied["conversations_added"], applied["items_added"]) == (0, 2, 3), applied
        repeated = fixture.call(socket, "desktop.archive.apply", **apply)
        assert repeated["contacts_added"] == repeated["conversations_added"] == repeated["items_added"] == 0, repeated
        contacts = fixture.call(socket, "archive.current.contacts", profile_id="global", query="alice")["rows"]
        assert len(contacts) == 1 and contacts[0]["name"] == "Alice from backup", contacts
        assert contacts[0]["identities"][0]["fields"] == [{"kind": "email", "value": "fixture-person@example.com"}]
        history = fixture.call(socket, "archive.current.conversations", profile_id="global", query="historical")["rows"]
        assert len(history) == 1 and history[0]["title"] == "Historical mail", history
        messages = fixture.call(socket, "archive.current.items", profile_id="global", archive_conversation_id=history[0]["id"])["rows"]
        assert {msg["summary"] for msg in messages} == {"Agenda for Alice", "Saved archive text"}, messages
        assert any(msg.get("attachment") == "mxc://most.local/" + digest and msg.get("sender_name") == "Alice from backup" for msg in messages), messages
        known = fixture.call(socket, "archive.current.items", profile_id="global", conversation_id=1, archive_conversation_id=history[0]["id"])["rows"]
        assert [row["summary"] for row in known] == ["Saved archive text"], known
        stored = fixture.call(socket, "media.path", uri="mxc://most.local/" + digest)["path"]
        assert pathlib.Path(stored).read_bytes() == attachment
        assert request(root, session, "archive.close", review=True)[0]["ok"]
        assert not (root / "reviews" / session).exists()
        reject(socket, "desktop.archive.apply", **apply)
        assert current.stat().st_ino == current_inode and proc.poll() is None
    finally:
        fixture.call(socket, "desktop.stop")
        assert proc.wait(timeout=15) == 0
    proc = fixture.start(root)
    try:
        assert len(fixture.call(socket, "archive.current.conversations", profile_id="global")["rows"]) == 2
        assert live_accounts(current) == accounts_before
        if "--window" in sys.argv[2:]:
            verify_window(root, history[0]["id"])
    finally:
        fixture.call(socket, "desktop.stop")
        assert proc.wait(timeout=15) == 0
    with sqlite3.connect(current) as db:
        assert db.execute("PRAGMA integrity_check").fetchone() == ("ok",)
        assert db.execute("SELECT count(*) FROM most_item").fetchone() == (2,)
        assert db.execute("SELECT count(*) FROM sqlite_master WHERE name='fixture_session'").fetchone() == (0,)
        assert db.execute("SELECT count(*) FROM most_current_archive").fetchone() == (1,)
    assert not list(root.glob("reviews/*/most"))
print("Packaged Mac import passed retained archive review, rollback, scope and receipt checks, idempotence, live/archived history, attachments, and restart.")
