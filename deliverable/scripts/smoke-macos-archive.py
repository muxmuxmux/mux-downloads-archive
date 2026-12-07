#!/usr/bin/env python3
"""Verify Mac archive recovery using a signed packaged helper and disposable Android-compatible bytes."""
import importlib.util
import json
import pathlib
import sqlite3
import subprocess
import sys
import tempfile
import uuid

sys.dont_write_bytecode = True
script = pathlib.Path(__file__).with_name("smoke-macos.py")
spec = importlib.util.spec_from_file_location("mux_fixture", script)
fixture = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fixture)
host = fixture.HOST


def helper(root, identifier, method, **fields):
    proc = subprocess.run(
        [host, "--archive-fixture", root, identifier],
        input=json.dumps({"method": method, **fields}), capture_output=True, text=True,
        timeout=60,
    )
    return json.loads(proc.stdout) if proc.returncode == 0 else {"ok": False}


with tempfile.TemporaryDirectory(prefix="mux-test.", dir="/private/tmp") as directory:
    root = pathlib.Path(directory)
    for name, contents, expected in [
        ("empty.age", b"", "archive is empty (0 bytes)"),
        ("partial.age", b"age-encryption.org/v1", "archive appears incomplete"),
        ("wrong.age", b"PK\x03\x04", "not a supported Mux archive"),
    ]:
        archive = root / name
        archive.write_bytes(contents)
        response = helper(root, str(uuid.uuid4()), "unified.verify", path=str(archive))
        assert not response["ok"] and expected in response["error"], response
    outbox = root / "outbox"
    outbox.mkdir()
    final = outbox / ("mux-settings-v1-" + "a" * 64 + ".json")
    staged = outbox / ".mux-settings-test.part"
    staged.write_bytes(b'{"fixture":1}')
    subprocess.run([host, "--publish-settings", staged, final], check=True, timeout=10)
    assert not staged.exists() and final.read_bytes() == b'{"fixture":1}'
    staged.write_bytes(b'{"fixture":2}')
    subprocess.run([host, "--publish-settings", staged, final], check=True, timeout=10)
    assert staged.exists() and final.read_bytes() == b'{"fixture":1}'
    proc = fixture.start(root)
    fixture.call(root / "core.sock", "desktop.stop")
    assert proc.wait(timeout=15) == 0
    (root / "data").rename(root / "most")
    database = root / "most" / "most.db"
    if not database.exists():
        database, = (root / "most").glob("*.db")
    fixture.seed(database)
    for encrypted in (False, True):
        archive = root / ("encrypted.mux" if encrypted else "plain.mux")
        identifier = str(uuid.uuid4())
        written = helper(root, identifier, "unified.write", name=archive.name, encrypted=encrypted)
        assert written["ok"], written
        code = written["result"].get("recoveryCode", "")
        if encrypted:
            assert helper(root, identifier, "unified.verify", path=str(archive))["error"] == "Backup recovery code required"
            assert not helper(root, identifier, "unified.verify", path=str(archive), code="wrong")["ok"]
        reviewed = helper(root, identifier, "unified.verify", path=str(archive), code=code)
        assert reviewed["ok"], reviewed
        receipt = reviewed["result"]
        coverage = receipt["manifest"]["coverage"]
        assert coverage and receipt["manifest"]["encrypted"] == encrypted
        selection = {"categories": sorted({row["category"] for row in coverage}),
                     "networks": ["imap"] if any(row["network"] == "imap" for row in coverage) else []}
        params = dict(path=str(archive), code=code, bytes=receipt["bytes"], digest=receipt["digest"],
                      encrypted=encrypted, selection=selection)
        assert not helper(root, identifier, "unified.prepare", **{**params, "digest": "a" * 64})["ok"]
        prepared = helper(root, identifier, "unified.prepare", **params)
        assert prepared["ok"], prepared
        token = prepared["result"]["token"]
        assert prepared["result"]["selectedRows"] > 0
        assert helper(root, identifier, "unified.activate", token=token)["ok"]
        active = root / "libraries" / identifier / "most"
        assert (active / ".most-restore-generation").is_file()
        assert not helper(root, identifier, "archive.close")["ok"]
        assert not helper(root, identifier, "unified.activate", token=token)["ok"]
        assert (active / ".most-restore-generation").is_file()
        cancelled = str(uuid.uuid4())
        assert helper(root, cancelled, "unified.prepare", **params)["ok"]
        assert helper(root, cancelled, "archive.close")["ok"]
        assert not (root / "libraries" / cancelled).exists()
    with sqlite3.connect(database) as original:
        assert original.execute("SELECT COUNT(*) FROM most_item").fetchone() == (2,)
print("Packaged Mac helper verified plain and encrypted archives, receipt binding, fresh-only activation, and cancellation.")
