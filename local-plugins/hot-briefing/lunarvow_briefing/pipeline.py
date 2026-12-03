from __future__ import annotations

import base64
import json
import logging
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime
from pathlib import Path

from .client import LunarVow
from .config import BJ, Config, Settings
from .images import attach_images
from .llm import Model, balanced_candidates, cluster_events, summarize
from .net import Fetcher
from .sources import Collector, enrich
from .state import State, fingerprints

LOG = logging.getLogger(__name__)


def render_preview(payload: dict, output: Path) -> tuple[Path, Path]:
    output.mkdir(parents=True, exist_ok=True)
    stem = payload["idempotency_key"].replace(":", "-")
    json_path = output / f"{stem}.json"
    md_path = output / f"{stem}.md"
    json_path.write_text(json.dumps(payload, ensure_ascii=False, indent=2), encoding="utf-8")
    lines = ["# " + payload["title"], "", "## 📋 概览", ""]
    index = 0
    for section in payload["sections"]:
        lines += [f"### 【{section['name']}】", ""]
        for item in section["items"]:
            index += 1
            lines.append(f"- #{index} {item['title']}")
        lines.append("")
    index = 0
    for section in payload["sections"]:
        for item in section["items"]:
            index += 1
            lines += [f"## #{index} 【{section['name']}】{item['title']}", "", item["lead"], "", item["detail"], "",
                      "来源：" + item["source"], ""]
            lines += [f"- {url}" for url in item["urls"]]
            for i, encoded in enumerate(item["images"]):
                image_dir = output / f"{stem}-images"
                image_dir.mkdir(exist_ok=True)
                image = image_dir / f"{index}-{i + 1}.jpg"
                image.write_bytes(base64.b64decode(encoded.removeprefix("base64://")))
                lines += ["", f"![配图 {i + 1}]({image_dir.name}/{image.name})"]
            lines.append("")
    md_path.write_text("\n".join(lines), encoding="utf-8")
    return json_path, md_path


def run(config: Config, settings: Settings, state: State, output: Path, *, dry_run: bool,
        scheduled: bool = False, now: datetime | None = None) -> dict | None:
    now = (now or datetime.now(BJ)).astimezone(BJ)
    day = now.strftime("%Y-%m-%d")
    key = f"briefing:{day}" if scheduled else "briefing:manual:" + now.strftime("%Y%m%dT%H%M%S%f")
    cloud = None if dry_run else LunarVow(settings)
    try:
        state.prune()
        if cloud:
            cloud.reconcile(state)
            if scheduled and state.was_confirmed(key):
                LOG.info("当日定时简报已确认送达，跳过重复采集与总结")
                return None
        fetcher = Fetcher(settings.proxy)
        candidates = state.unseen(Collector(fetcher, settings.newsnow_url).collect(config, state))
        candidates = balanced_candidates(candidates, config)
        LOG.info("收集到 %d 条未推候选", len(candidates))
        if not candidates:
            return None
        model = Model(settings)
        clusters = cluster_events(model, candidates, config)
        # Only selected events need article HTTP requests; X outage cannot consume these slots.
        members = {m.id: m for c in clusters for m in c.members[:3]}
        with ThreadPoolExecutor(max_workers=4) as pool:
            list(pool.map(lambda c: enrich(c, fetcher), members.values()))
        sections = summarize(model, clusters, config)
        if not sections:
            LOG.warning("本轮没有有效新闻，不占用云端当日名额")
            return None
        attach_images(sections, fetcher)
        used = {member for s in sections for item in s["items"] for member in item.pop("_members", [])}
        payload = {"idempotency_key": key, "title": f"LunarVow 热点简报 · {day}",
                   "trigger_kind": "scheduled" if scheduled else "manual", "sections": sections}
        paths = render_preview(payload, output)
        LOG.info("预览已输出：%s；%s", paths[0], paths[1])
        if cloud:
            result = cloud.push(payload)
            keys = list(dict.fromkeys(k for c in candidates if c.id in used for k in fingerprints(c)))
            if not result.get("duplicate") or cloud.matches_archive(result["run_id"], payload):
                state.accept(key, result["run_id"], keys)
            # A duplicate may refer to an older payload; never mark new candidates as delivered.
            LOG.info("云端已接收：run=%s state=%s duplicate=%s（入队不等于已送达）",
                     result["run_id"], result["state"], bool(result.get("duplicate")))
        return payload
    finally:
        if cloud:
            cloud.close()
