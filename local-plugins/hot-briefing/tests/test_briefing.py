from __future__ import annotations

import base64
import io
import json
import tempfile
import threading
import time
import unittest
from datetime import datetime, timedelta
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from unittest.mock import patch

from PIL import Image

from lunarvow_briefing.__main__ import next_run, schedule_times
from lunarvow_briefing.client import LunarVow, PushError
from lunarvow_briefing.config import BJ, Candidate, Config, Section, Settings, load_config
from lunarvow_briefing.demo import demo
from lunarvow_briefing.images import MAX_BYTES, attach_images, compress
from lunarvow_briefing.llm import Cluster, balanced_candidates, parse_json, summarize
from lunarvow_briefing.net import Fetcher, NetworkError, endpoint
from lunarvow_briefing.pipeline import run
from lunarvow_briefing.sources import Collector, html_images
from lunarvow_briefing.state import RETENTION, State, fingerprints, normalize_title, normalize_url


ROOT = Path(__file__).resolve().parent.parent


class ConfigStateTests(unittest.TestCase):
    def test_template_and_environment(self):
        config = load_config(ROOT / "config/sections.yaml", {"X_AI_LIST_ID": "12345", "RSSHUB_BASE_URL": "http://rsshub:1200"})
        self.assertEqual(len(config.sections), 6)
        self.assertEqual(config.sections[0].name, "要闻")
        x = [s for section in config.sections for s in section.sources if s.is_x]
        self.assertEqual(len(x), 1)
        self.assertEqual(x[0].address, "http://rsshub:1200/twitter/list/12345")

    def test_custom_sections_and_explicit_keyword_rules(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "sections.yaml"
            path.write_text('sections:\n- name: 我的板块\n  priority: 1\n  max_items: 2\n  keywords: ["+AI", "!广告", 模型, 产品]\n  sources:\n  - {kind: newsnow, platform: zhihu}\n', encoding="utf-8")
            config = load_config(path, {})
        section = config.sections[0]
        self.assertEqual(section.max_items, 2)
        self.assertTrue(section.matches("新AI模型发布"))
        self.assertTrue(section.matches("AI产品v1.2"))
        self.assertFalse(section.matches("产品发布"))
        self.assertFalse(section.matches("AI模型广告"))

    def test_normalization_preserves_versions_and_meaningful_queries(self):
        self.assertEqual(normalize_url("https://Example.org/a/?utm_source=x&id=2#top"), normalize_url("http://example.org/a?id=2"))
        self.assertNotEqual(normalize_url("https://example.org/a?id=2"), normalize_url("https://example.org/a?id=3"))
        self.assertEqual(normalize_title(" ＡＩ  模型发布！ "), normalize_title("ai 模型发布"))
        self.assertNotEqual(normalize_title("模型v1.2"), normalize_title("模型v12"))

    def test_dedup_requires_delivery_and_expires_after_72_hours(self):
        state = State(":memory:")
        self.addCleanup(state.close)
        first = Candidate("模型v1.2", "https://example.org/a?utm_source=x", "媒体", hints=["要闻"])
        alias = Candidate("不同标题", "https://example.org/a", "官网", first_party=True, hints=["模型发布"], published_at="2026-12-03")
        unique = state.unseen([first, alias])
        self.assertEqual(len(unique), 1)
        self.assertEqual(unique[0].hints, ["要闻", "模型发布"])
        self.assertTrue(unique[0].first_party)
        self.assertEqual(unique[0].published_at, "2026-12-03")
        keys = fingerprints(first)
        state.accept("daily:1", 1, keys)
        self.assertEqual(len(state.unseen([first])), 1)  # 202 is not delivery.
        state.settle("daily:1", keys, True)
        self.assertTrue(state.was_confirmed("daily:1"))
        self.assertEqual(state.unseen([first]), [])
        self.assertEqual(state.unseen([Candidate(first.title, "https://other.org/story", "别站")]), [])
        state.db.execute("UPDATE seen SET sent_at=?", (time.time() - RETENTION - 1,))
        state.db.commit()
        self.assertEqual(len(state.unseen([first])), 1)

    def test_x_attempt_budget_survives_failed_fetches_and_reopens(self):
        state = State(":memory:")
        self.addCleanup(state.close)
        self.assertTrue(state.reserve_x_poll("list:1", 100000))
        self.assertTrue(state.reserve_x_poll("list:1", 100001))
        self.assertFalse(state.reserve_x_poll("list:1", 100002))
        self.assertTrue(state.reserve_x_poll("list:2", 100002))
        self.assertTrue(state.reserve_x_poll("list:1", 100002 + 24 * 3600))

    def test_schedule_skips_missed_time(self):
        now = datetime(2026, 12, 3, 21, 16, tzinfo=BJ)
        self.assertEqual(next_run(now, schedule_times("21:15")), datetime(2026, 12, 4, 21, 15, tzinfo=BJ))
        self.assertEqual(schedule_times("21:15,09:00"), ["09:00", "21:15"])
        with self.assertRaises(ValueError):
            schedule_times("09:00,12:00,21:15")

    def test_bad_yaml_and_invalid_port_are_reported(self):
        from lunarvow_briefing.config import http_url
        self.assertFalse(http_url("http://host:invalid/rss"))
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "sections.yaml"
            for content in ("sections: [", "sections: [null]", "sections: [{name: a, sources: invalid}]"):
                path.write_text(content, encoding="utf-8")
                with self.assertRaises(ValueError):
                    load_config(path, {})


class ImageModelTests(unittest.TestCase):
    def picture(self, size=(2200, 1200), mode="RGB"):
        image = Image.effect_noise(size, 90).convert(mode)
        output = io.BytesIO()
        image.save(output, "PNG")
        return output.getvalue()

    def test_jpeg_size_dimensions_and_transparency(self):
        for mode in ("RGB", "RGBA"):
            encoded = compress(self.picture(mode=mode))
            image = Image.open(io.BytesIO(encoded))
            self.assertEqual(image.format, "JPEG")
            self.assertLessEqual(max(image.size), 1080)
            self.assertLessEqual(len(encoded), MAX_BYTES)
        with self.assertRaises(ValueError):
            compress(self.picture((32, 32)))

    def test_gif_first_frame(self):
        output = io.BytesIO()
        first = Image.new("RGB", (320, 180), "red")
        first.save(output, "GIF", save_all=True, append_images=[Image.new("RGB", (320, 180), "blue")], duration=100)
        image = Image.open(io.BytesIO(compress(output.getvalue())))
        self.assertGreater(image.getpixel((100, 100))[0], 200)

    def test_fifteen_image_budget_and_failed_download_keep_text(self):
        raw = self.picture((800, 450))
        class FakeFetcher:
            def get(self, url, **_):
                if url == "broken":
                    raise NetworkError("failed")
                return raw
        sections = [{"name": "要闻", "items": [{"title": f"新闻{i}", "_image_urls": ["ok", "ok2"]} for i in range(8)]},
                    {"name": "模型发布", "items": [{"title": "保留文字", "_image_urls": ["ok3"]}]}]
        attach_images(sections, FakeFetcher())
        self.assertEqual(sum(len(i["images"]) for s in sections for i in s["items"]), 15)
        self.assertEqual(sections[1]["items"][0]["images"], [])
        self.assertNotIn("_image_urls", sections[1]["items"][0])
        failed = [{"name": "要闻", "items": [{"title": "保留文字", "_image_urls": ["broken", "ok"]}]}]
        attach_images(failed, FakeFetcher())
        self.assertEqual(failed[0]["items"][0]["title"], "保留文字")
        self.assertEqual(len(failed[0]["items"][0]["images"]), 1)

    def test_image_discovery_filters_avatars_and_pixels(self):
        html = '<article><img src="/profile_images/avatar.png"><img src="/pixel.gif" width="1" height="1"><img src="/photo.jpg" width="900" height="600"></article>'
        self.assertEqual(html_images(html, "https://example.org/story"), ["https://example.org/photo.jpg"])

    def test_atom_and_freshness(self):
        from lunarvow_briefing.config import Source
        class FakeFetcher:
            def get(self, *_args, **_kwargs):
                return f'''<feed xmlns="http://www.w3.org/2005/Atom"><title>官方</title>
                <entry><title>新版本</title><link href="https://official.org/new"/><updated>{datetime.now(BJ).isoformat()}</updated><summary>版本3.0支持ARM64</summary></entry>
                <entry><title>旧版本</title><link href="https://official.org/old"/><updated>2000-01-01T00:00:00Z</updated></entry></feed>'''.encode()
        rows = Collector(FakeFetcher(), "").fetch(Source("官方", "rss", "https://official.org/feed", True), 20)
        self.assertEqual(len(rows), 1)
        self.assertEqual(rows[0].url, "https://official.org/new")
        self.assertIn("ARM64", rows[0].snippet)
        self.assertTrue(rows[0].published_at)

    def test_json_thought_and_fence_tolerance(self):
        self.assertEqual(parse_json('<think>{"items":["bad reasoning"]}</think>\n```json\n{"items":[]}\n```', "items"), {"items": []})

    def test_bad_summary_item_is_skipped_and_primary_links_win(self):
        members = [Candidate("主资料", "https://official.org/a", "官网", first_party=True, id="c1", images=["https://official.org/a.jpg"]),
                   Candidate("媒体", "https://media.org/b", "媒体", id="c2")]
        clusters = [Cluster("e1", "自定义", members), Cluster("e2", "自定义", members)]
        class FakeModel:
            def ask(self, *_):
                return {"items": [{"cluster_id": "e2", "title": 99},
                                  {"cluster_id": "e1", "title": "中文标题", "lead": "导语", "detail": "版本2.1要求3.11+",
                                   "urls": ["https://invented.org/", "https://media.org/b"], "image_refs": ["c1:0", "unknown:0"]}]}
        result = summarize(FakeModel(), clusters, Config([Section("自定义", 1, 3)]))
        self.assertEqual(len(result[0]["items"]), 1)
        item = result[0]["items"][0]
        self.assertEqual(item["urls"][0], "https://official.org/a")
        self.assertNotIn("https://invented.org/", item["urls"])
        self.assertEqual(item["_image_urls"], ["https://official.org/a.jpg"])

    def test_candidate_budget_does_not_starve_last_section(self):
        config = Config([Section("要闻", 1, 3), Section("游戏", 2, 3)], max_candidates=4)
        candidates = [Candidate(str(i), f"https://example.org/{i}", "源", hints=["要闻"], id=str(i)) for i in range(10)]
        candidates.append(Candidate("游戏", "https://example.org/game", "源", hints=["游戏"], id="game"))
        selected = balanced_candidates(candidates, config)
        self.assertEqual(len(selected), 4)
        self.assertIn("game", [c.id for c in selected])


class CloudServer:
    def __init__(self):
        self.requests = []
        self.runs = {}
        self.lose_first_ack = False
        owner = self
        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *_):
                pass
            def reply(self, status, data):
                body = json.dumps(data).encode()
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
            def do_GET(self):
                owner.requests.append(("GET", self.path, dict(self.headers), b""))
                if self.headers.get("Authorization") != "Basic " + base64.b64encode(b"admin:test-password").decode():
                    self.reply(401, {})
                elif self.path == "/api/auth/session":
                    self.reply(200, {"csrf_token": "test-csrf"})
                else:
                    self.reply(200, {"runs": list(owner.runs.values())})
            def do_POST(self):
                raw = self.rfile.read(int(self.headers["Content-Length"]))
                owner.requests.append(("POST", self.path, dict(self.headers), raw))
                if self.headers.get("X-CSRF-Token") != "test-csrf":
                    self.reply(403, {})
                    return
                body = json.loads(raw)
                key = body["idempotency_key"]
                duplicate = key in owner.runs
                if not duplicate:
                    summary = {"title": body["title"], "sections": [{"name": s["name"], "items": [
                        {k: i[k] for k in ("title", "lead", "detail", "urls", "source")} for i in s["items"]]} for s in body["sections"]]}
                    owner.runs[key] = {"id": len(owner.runs) + 1, "state": "sending", "created_at": datetime.now(BJ).isoformat(), "summary_json": summary}
                run = owner.runs[key]
                if owner.lose_first_ack and not duplicate:
                    self.reply(503, {})
                else:
                    self.reply(200 if duplicate else 202, {"run_id": run["id"], "state": run["state"], "duplicate": duplicate})
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()
        self.url = f"http://127.0.0.1:{self.server.server_port}"
    def close(self):
        self.server.shutdown()
        self.server.server_close()
        self.thread.join()


class ClientPipelineTests(unittest.TestCase):
    def setUp(self):
        self.server = CloudServer()
        self.addCleanup(self.server.close)
        self.client = LunarVow(Settings(cloud_url=self.server.url, admin_password="test-password"))
        self.addCleanup(self.client.close)
        self.payload = {"idempotency_key": "briefing:2026-12-03", "title": "今日热点", "trigger_kind": "scheduled",
                        "sections": [{"name": "要闻", "items": [{"title": "新闻", "lead": "导语", "detail": "详情2.1",
                                                                  "urls": ["https://example.org/a"], "source": "官网", "images": []}]}]}

    def test_basic_csrf_body_and_202_200_idempotency(self):
        with patch.object(self.client.session, "post", wraps=self.client.session.post) as post:
            first = self.client.push(self.payload)
            second = self.client.push(self.payload)
            self.assertEqual(post.call_args.kwargs["timeout"], (6, 60))
        self.assertFalse(first["duplicate"])
        self.assertTrue(second["duplicate"])
        self.assertEqual(first["run_id"], second["run_id"])
        self.assertEqual(len(self.server.runs), 1)
        self.assertEqual([r[0] for r in self.server.requests], ["GET", "POST", "GET", "POST"])
        for method, path, headers, raw in self.server.requests:
            self.assertTrue(headers["Authorization"].startswith("Basic "))
            if method == "POST":
                self.assertEqual(path, "/api/admin/briefing/ingest")
                self.assertEqual(headers["X-CSRF-Token"], "test-csrf")
                self.assertEqual(json.loads(raw), self.payload)
                self.assertEqual(headers["Content-Type"], "application/json")

    def test_lost_ack_retries_same_bytes_and_key(self):
        self.server.lose_first_ack = True
        result = self.client.push(self.payload)
        self.assertTrue(result["duplicate"])
        bodies = [r[3] for r in self.server.requests if r[0] == "POST"]
        self.assertEqual(len(bodies), 2)
        self.assertEqual(bodies[0], bodies[1])
        self.assertEqual(len(self.server.runs), 1)

    def test_accepted_is_not_sent_and_receipts_settle_fingerprints(self):
        state = State(":memory:")
        self.addCleanup(state.close)
        candidate = Candidate("新闻", "https://example.org/a", "官网")
        result = self.client.push(self.payload)
        keys = fingerprints(candidate)
        key = self.payload["idempotency_key"]
        state.accept(key, result["run_id"], keys)
        self.client.reconcile(state)
        self.assertEqual(len(state.unseen([candidate])), 1)
        self.server.runs[key]["delivery_report"] = [{"state": "confirmed"}]
        self.client.reconcile(state)
        self.assertEqual(state.unseen([candidate]), [])
        self.assertTrue(state.was_confirmed(key))

    def test_duplicate_archive_distinguishes_lost_ack_from_different_news(self):
        self.server.lose_first_ack = True
        result = self.client.push(self.payload)
        self.assertTrue(result["duplicate"])
        self.assertTrue(self.client.matches_archive(result["run_id"], self.payload))
        other = json.loads(json.dumps(self.payload))
        other["sections"][0]["items"][0]["detail"] = "另一次请求的不同新闻事实"
        self.assertFalse(self.client.matches_archive(result["run_id"], other))

    def test_failed_receipt_does_not_mark_seen(self):
        state = State(":memory:")
        self.addCleanup(state.close)
        candidate = Candidate("未送达", "https://example.org/f", "官网")
        result = self.client.push(self.payload)
        key = self.payload["idempotency_key"]
        state.accept(key, result["run_id"], fingerprints(candidate))
        self.server.runs[key]["state"] = "failed"
        self.client.reconcile(state)
        self.assertEqual(len(state.unseen([candidate])), 1)
        self.assertEqual(state.pending(), [])

    def test_endpoint_preserves_internal_http_and_query(self):
        self.assertEqual(endpoint("http://gateway:3000/v1?api-version=1", "chat/completions"), "http://gateway:3000/v1/chat/completions?api-version=1")

    def test_full_mock_dry_run_x_failure_and_beijing_keys(self):
        config = Config([Section("自定义板块", 1, 4), Section("开发专区", 2, 3)])
        state = State(":memory:")
        self.addCleanup(state.close)
        with tempfile.TemporaryDirectory() as directory, demo(config) as (mock_config, settings):
            output = Path(directory)
            payload = run(mock_config, settings, state, output, dry_run=True, scheduled=True,
                          now=datetime(2026, 12, 3, 23, 0, tzinfo=BJ) + timedelta(hours=2))
            self.assertEqual(payload["idempotency_key"], "briefing:2026-12-04")
            self.assertEqual(payload["trigger_kind"], "scheduled")
            self.assertEqual(payload["sections"][0]["name"], "自定义板块")
            self.assertEqual([s["name"] for s in payload["sections"]], ["自定义板块", "开发专区"])
            self.assertEqual(sum(len(s["items"]) for s in payload["sections"]), 2)
            first = payload["sections"][0]["items"][0]
            self.assertEqual(set(first), {"title", "lead", "detail", "urls", "source", "images"})
            self.assertEqual(len(first["urls"]), 2)  # official + media, same event
            self.assertTrue(first["images"][0].startswith("base64://"))
            self.assertEqual(len(list(output.glob("*.json"))), 1)
            self.assertEqual(len(list(output.glob("*.md"))), 1)
            self.assertEqual(state.pending(), [])
            self.assertEqual(self.server.requests, [])  # dry-run never calls cloud, even session.


if __name__ == "__main__":
    unittest.main()
