"""Shared helpers for the protected Mac release (release-mac-maintenance.py).

They locate the installed app, its data and updater state, stop and inspect mux processes, read
the Store read-only and fingerprint a cold copy. Release ops scripts load this file from the
repository checkout, so a reboot that clears temporary folders cannot break a release.
"""

import collections
import fcntl
import hashlib
import importlib.util
import json
import os
import pathlib
import shutil
import socket
import sqlite3
import stat
import subprocess
import time
import tempfile

os.umask(0o077)
APP = pathlib.Path('/Applications/mux.app')
SUPPORT = pathlib.Path.home() / 'Library/Application Support'
DATA = SUPPORT / 'mux'
UPDATER = SUPPORT / 'mux-desktop-updater'
PLIST = pathlib.Path.home() / 'Library/LaunchAgents/io.most.desktop.updater.plist'
GUI = f'gui/{os.getuid()}'
SERVICE = f'{GUI}/io.most.desktop.updater'
SOCK = pathlib.Path(f'/private/tmp/io.most.desktop-{os.getuid()}/core.sock')


def run(*args, timeout=20, **settings):
    return subprocess.run(args, check=True, timeout=timeout, text=True, **settings)


def wait_out(predicate, label, limit=15):
    deadline = time.monotonic() + limit
    while predicate():
        if time.monotonic() >= deadline:
            raise RuntimeError(f'Timed out waiting for {label}')
        time.sleep(.15)


def installed_procs(name=None):
    expected = str(APP / 'Contents/MacOS') + '/'
    result = run('/bin/ps', '-axo', 'pid=,comm=', capture_output=True).stdout
    return {int(pid): comm.rstrip().removeprefix(expected) for line in result.splitlines()
            if (words := line.strip().split(None, 1)) and len(words) == 2
            and (pid := words[0]).isdecimal() and (comm := words[1]).startswith(expected)
            and (name is None or comm.rstrip() == expected + name)}


def check_no_writer():
    assert not installed_procs() and not SOCK.exists(), 'Mux process or socket still active'
    result = subprocess.run(['/usr/sbin/lsof', '-F', 'p', '+D', DATA], capture_output=True, text=True)
    pids = {int(line[1:]) for line in result.stdout.splitlines() if line.startswith('p') and line[1:].isdecimal()}
    assert not pids.difference({os.getpid()}), 'Another process holds a live Store file'
    assert result.returncode in (0,1) and not result.stderr.strip(), 'Could not verify open Store files'


def rpc(method, params=None):
    with socket.socket(socket.AF_UNIX) as connection:
        connection.settimeout(5)
        connection.connect(str(SOCK))
        connection.sendall(json.dumps({'method': method, 'params': params or {}}).encode()+b'\n')
        with connection.makefile('rb') as answer:
            response=json.loads(answer.readline())
    if not response.get('ok'):
        raise RuntimeError(f'{method} was unavailable')
    return response.get('result')


def ro(database):
    connection = sqlite3.connect(database.as_uri()+'?mode=ro', uri=True, timeout=5)
    connection.execute('PRAGMA query_only=ON')
    return connection


def quiet():
    with ro(DATA/'most.db') as db:
        pending = db.execute("SELECT count(*) FROM most_item WHERE send_status IN ('queued','pending','sending','retrying')").fetchone()[0]
        scheduled = db.execute("SELECT count(*) FROM most_scheduled_send WHERE status='sending' OR (status='pending' AND due_ts<=?)",
                               (int(time.time()*1000)+300000,)).fetchone()[0]
        imports = db.execute("SELECT count(*) FROM most_gphotos_part WHERE state IN ('queued','pending','downloading','probing','importing','running','saving','staging')").fetchone()[0]
        assert (pending, scheduled, imports) == (0,0,0), 'Outbound or import work became active'
        return db.execute('SELECT state FROM most_account').fetchall()


def freeze_state(directory):
    hashes = {}
    for dirpath, dirs, names in os.walk(directory, followlinks=False):
        parent=pathlib.Path(dirpath)
        for n in dirs+names:
            p=parent/n
            meta=p.lstat()
            key=p.relative_to(directory).as_posix()
            mode=stat.S_IMODE(meta.st_mode)
            if stat.S_ISLNK(meta.st_mode):
                hashes[key]=('link', mode, os.readlink(p))
            elif stat.S_ISDIR(meta.st_mode):
                hashes[key]=('dir', mode)
            elif stat.S_ISREG(meta.st_mode):
                with p.open('rb') as chunk:
                    hashes[key]=('file', mode, meta.st_size, hashlib.file_digest(chunk,'sha256').hexdigest())
                final=p.lstat()
                assert (final.st_ino,final.st_size,final.st_mtime_ns)==(meta.st_ino,meta.st_size,meta.st_mtime_ns), 'Store changed while hashing'
            else:
                raise RuntimeError('Unexpected file type in cold Store')
    return hashes


def dump_rows(connection, query):
    digest=hashlib.sha256()
    count=0
    for row in connection.execute(query):
        digest.update(repr(row).encode('utf-8','backslashreplace')+b'\0')
        count+=1
    return count,digest.hexdigest()


def snapshot_db(path, version_query, skip_tables):
    with ro(path) as db:
        assert db.execute('PRAGMA integrity_check').fetchall()==[('ok',)], 'SQLite integrity check failed'
        schema=tuple(row for row in db.execute('SELECT type,name,tbl_name,sql FROM sqlite_schema WHERE sql IS NOT NULL ORDER BY type,name')
                     if not row[2].startswith('most_current_archive'))
        fingerprints={}
        for type_,name,table,sql in schema:
            if type_!='table' or name in skip_tables or name.startswith('sqlite_') or sql.startswith(('CREATE VIRTUAL TABLE','CREATE TABLE IF NOT EXISTS')) and 'USING fts' in sql:
                continue
            table_q='"'+name.replace('"','""')+'"'
            columns=db.execute(f'PRAGMA table_info({table_q})').fetchall()
            order=','.join(str(index+1) for index in range(len(columns)))
            assert order
            fingerprints[name]=dump_rows(db, f'SELECT * FROM {table_q} ORDER BY {order}')
        keys=dump_rows(db,'PRAGMA foreign_key_check')
        return (db.execute(version_query).fetchone()[0], schema, fingerprints, keys)


def copy(source, dest):
    run('/usr/bin/ditto','--rsrc','--extattr','--acl',source,dest,timeout=40,stdout=subprocess.DEVNULL)
