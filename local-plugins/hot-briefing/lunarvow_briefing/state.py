from __future__ import annotations

import hashlib
import json
import re
import sqlite3
import time
import unicodedata
from pathlib import Path
from urllib.parse import parse_qsl, urlencode, urlsplit

from .config import Candidate

RETENTION = 72 * 3600


def normalize_url(url: str) -> str:
    parsed = urlsplit(url)
    host = (parsed.hostname or "").lower()
    if parsed.port and parsed.port not in {80, 443}:
        host += f":{parsed.port}"
    query = sorted((k, v) for k, v in parse_qsl(parsed.query, keep_blank_values=True)
                   if not k.casefold().startswith("utm_") and k.casefold() not in {"fbclid", "gclid", "spm"})
    return host + (parsed.path.rstrip("/") or "/") + ("?" + urlencode(query) if query else "")


def normalize_title(title: str) -> str:
    return re.sub(r"\s+", " ", unicodedata.normalize("NFKC", title).casefold()).strip(" !！?？。")


def fingerprints(candidate: Candidate) -> list[str]:
    return [kind + ":" + hashlib.sha256(value.encode()).hexdigest()
            for kind, value in [("url", normalize_url(candidate.url)), ("title", normalize_title(candidate.title))]]


class State:
    def __init__(self, path: Path | str):
        if str(path) != ":memory:":
            Path(path).parent.mkdir(parents=True, exist_ok=True)
        self.db = sqlite3.connect(str(path))
        self.db.executescript("""
            CREATE TABLE IF NOT EXISTS seen(fingerprint TEXT PRIMARY KEY, sent_at REAL NOT NULL);
            CREATE TABLE IF NOT EXISTS accepted(key TEXT PRIMARY KEY, run_id INTEGER, fingerprints TEXT, created_at REAL, confirmed INTEGER NOT NULL DEFAULT 0);
            CREATE TABLE IF NOT EXISTS x_polls(source TEXT, polled_at REAL NOT NULL);
            CREATE INDEX IF NOT EXISTS x_polls_source ON x_polls(source, polled_at);
        """)

    def close(self):
        self.db.close()

    def prune(self, now: float | None = None):
        now = time.time() if now is None else now
        with self.db:
            for table, column in [("seen", "sent_at"), ("accepted", "created_at"), ("x_polls", "polled_at")]:
                self.db.execute(f"DELETE FROM {table} WHERE {column}<?", (now - RETENTION,))

    def unseen(self, candidates: list[Candidate]) -> list[Candidate]:
        self.prune()
        known = {row[0] for row in self.db.execute("SELECT fingerprint FROM seen")}
        by_url: dict[str, Candidate] = {}
        for candidate in candidates:
            if known.intersection(fingerprints(candidate)):
                continue
            key = normalize_url(candidate.url)
            if previous := by_url.get(key):
                previous.hints = list(dict.fromkeys(previous.hints + candidate.hints))
                previous.images = list(dict.fromkeys(previous.images + candidate.images))
                previous.first_party |= candidate.first_party
                previous.published_at = previous.published_at or candidate.published_at
                previous.snippet = max((previous.snippet, candidate.snippet), key=len)
                previous.source = " / ".join(dict.fromkeys(previous.source.split(" / ") + candidate.source.split(" / ")))
                continue
            by_url[key] = candidate
        result = list(by_url.values())
        for i, candidate in enumerate(result):
            candidate.id = f"c{i + 1}"
        return result

    def reserve_x_poll(self, key: str, now: float | None = None) -> bool:
        # Reserve before IO. Failed X requests also consume the budget; no retry storm.
        now = time.time() if now is None else now
        with self.db:
            self.db.execute("BEGIN IMMEDIATE")
            count = self.db.execute("SELECT count(*) FROM x_polls WHERE source=? AND polled_at>?",
                                    (key, now - 24 * 3600)).fetchone()[0]
            if count >= 2:
                return False
            self.db.execute("INSERT INTO x_polls VALUES(?,?)", (key, now))
        return True

    def accept(self, key: str, run_id: int, keys: list[str]):
        with self.db:
            self.db.execute("INSERT OR IGNORE INTO accepted(key,run_id,fingerprints,created_at) VALUES(?,?,?,?)",
                            (key, run_id, json.dumps(keys), time.time()))

    def pending(self) -> list[tuple[str, int, list[str]]]:
        return [(key, run, json.loads(keys)) for key, run, keys in
                self.db.execute("SELECT key,run_id,fingerprints FROM accepted WHERE confirmed=0")]

    def was_confirmed(self, key: str) -> bool:
        return bool(self.db.execute("SELECT 1 FROM accepted WHERE key=? AND confirmed=1", (key,)).fetchone())

    def settle(self, key: str, keys: list[str], confirmed: bool, sent_at: float | None = None):
        with self.db:
            if confirmed:
                self.db.executemany("INSERT OR REPLACE INTO seen VALUES(?,?)", [(k, sent_at or time.time()) for k in keys])
                self.db.execute("UPDATE accepted SET confirmed=1 WHERE key=?", (key,))
            else:
                self.db.execute("DELETE FROM accepted WHERE key=?", (key,))
