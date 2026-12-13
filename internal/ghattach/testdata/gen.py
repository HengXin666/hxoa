#!/usr/bin/env python3
# Regenerates the cookie store fixtures: python3 gen.py (needs the cryptography package)
import hashlib, os, shutil, sqlite3
from cryptography.hazmat.primitives import hashes, padding
from cryptography.hazmat.primitives.ciphers import Cipher, algorithms, modes
from cryptography.hazmat.primitives.kdf.pbkdf2 import PBKDF2HMAC

here = os.path.dirname(os.path.abspath(__file__))
FF = ("CREATE TABLE moz_cookies (id INTEGER PRIMARY KEY, originAttributes TEXT NOT NULL DEFAULT '', name TEXT, value TEXT, "
      "host TEXT, path TEXT, expiry INTEGER, lastAccessed INTEGER, creationTime INTEGER, isSecure INTEGER, isHttpOnly INTEGER, "
      "inBrowserElement INTEGER DEFAULT 0, sameSite INTEGER DEFAULT 0, rawSameSite INTEGER DEFAULT 0, schemeMap INTEGER DEFAULT 0, "
      "CONSTRAINT moz_uniqueid UNIQUE (name, host, path, originAttributes))")
ROW = "INSERT INTO moz_cookies (originAttributes,name,value,host,path,expiry,lastAccessed,creationTime,isSecure,isHttpOnly) VALUES (?,?,?,?,?,?,0,0,1,1)"


def fresh(name):
    for suf in ("", "-wal", "-shm"):
        p = os.path.join(here, name + suf)
        if os.path.exists(p):
            os.remove(p)
    return os.path.join(here, name)


def firefox():
    db = sqlite3.connect(fresh("firefox.sqlite"))
    db.execute("PRAGMA page_size=1024")
    db.execute(FF)
    for i in range(300):
        db.execute(ROW, ("", f"filler{i}", "x" * 40, f"site{i}.example", "/", 4102444800))
    db.execute(ROW, ("", "user_session", "sess-ff", "github.com", "/", 4102444800))
    db.execute(ROW, ("", "logged_in", "yes", ".github.com", "/", 4102444800000))
    db.execute(ROW, ("", "big", "b" * 5000, "github.com", "/", 0))
    db.execute(ROW, ("", "user_session", "gist", "gist.github.com", "/", 4102444800))
    db.execute(ROW, ("^userContextId=1", "user_session", "container", "github.com", "/", 4102444800))
    db.commit()
    db.close()


def firefox_wal():
    path = fresh("firefox-wal.sqlite")
    db = sqlite3.connect(path)
    db.execute("PRAGMA journal_mode=WAL")
    db.execute("PRAGMA wal_autocheckpoint=0")
    db.execute(FF)
    db.execute(ROW, ("", "logged_in", "yes", ".github.com", "/", 4102444800))
    db.commit()
    db.execute("PRAGMA wal_checkpoint(TRUNCATE)")
    db.execute(ROW, ("", "user_session", "sess-wal", "github.com", "/", 4102444800))
    db.commit()
    tmp = path + ".tmp"
    shutil.copy(path, tmp)
    shutil.copy(path + "-wal", tmp + "-wal")
    db.close()
    os.replace(tmp, path)
    os.replace(tmp + "-wal", path + "-wal")
    if os.path.exists(path + "-shm"):
        os.remove(path + "-shm")


def chrome():
    key = PBKDF2HMAC(hashes.SHA1(), 16, b"saltysalt", 1).derive(b"peanuts")

    def enc(host, value):
        pad = padding.PKCS7(128).padder()
        data = pad.update(hashlib.sha256(host.encode()).digest() + value.encode()) + pad.finalize()
        e = Cipher(algorithms.AES(key), modes.CBC(b" " * 16)).encryptor()
        return b"v10" + e.update(data) + e.finalize()

    db = sqlite3.connect(fresh("chrome.sqlite"))
    db.execute("CREATE TABLE meta(key LONGVARCHAR NOT NULL UNIQUE PRIMARY KEY, value LONGVARCHAR)")
    db.execute("INSERT INTO meta VALUES ('version','24')")
    db.execute("CREATE TABLE cookies(creation_utc INTEGER NOT NULL, host_key TEXT NOT NULL, top_frame_site_key TEXT NOT NULL, "
               "name TEXT NOT NULL, value TEXT NOT NULL, encrypted_value BLOB NOT NULL, path TEXT NOT NULL, expires_utc INTEGER NOT NULL, "
               "is_secure INTEGER NOT NULL, is_httponly INTEGER NOT NULL)")
    exp = (4102444800 + 11644473600) * 1000000
    for host, name, value in [("github.com", "user_session", "sess-chrome"), (".github.com", "logged_in", "yes"),
                              ("example.com", "other", "no")]:
        db.execute("INSERT INTO cookies VALUES (0,?,'',?,'',?,'/',?,1,1)", (host, name, enc(host, value), exp))
    db.commit()
    db.close()


firefox()
firefox_wal()
chrome()
