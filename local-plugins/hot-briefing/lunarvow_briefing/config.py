from __future__ import annotations

import logging
import os
import re
from dataclasses import dataclass, field
from datetime import timedelta, timezone
from pathlib import Path
from urllib.parse import urlsplit

import yaml

BJ = timezone(timedelta(hours=8), "Asia/Shanghai")
LOG = logging.getLogger(__name__)


def http_url(value: str) -> bool:
    try:
        parsed = urlsplit(value)
        _ = parsed.port
        return parsed.scheme in {"http", "https"} and bool(parsed.hostname) and parsed.username is None
    except ValueError:
        return False


def expand(value: str, env: dict[str, str]) -> str:
    return re.sub(r"\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-(.*?))?\}",
                  lambda m: env.get(m[1]) or m[2] or m[0], value)


@dataclass(frozen=True)
class Source:
    name: str
    kind: str
    address: str
    first_party: bool = False
    is_x: bool = False
    max_age_hours: int = 72

    @property
    def key(self) -> str:
        return f"{self.kind}:{self.address}"


@dataclass(frozen=True)
class Section:
    name: str
    priority: int
    max_items: int
    keywords: tuple[str, ...] = ()
    sources: tuple[Source, ...] = ()

    def matches(self, text: str) -> bool:
        text = text.casefold()
        words = [w for w in self.keywords if not w.startswith(("+", "!"))]
        return (all(w[1:].casefold() in text for w in self.keywords if w.startswith("+"))
                and not any(w[1:].casefold() in text for w in self.keywords if w.startswith("!"))
                and (not words or any(w.casefold() in text for w in words)))


@dataclass
class Config:
    sections: list[Section]
    max_candidates: int = 80
    per_source_limit: int = 20


def load_config(path: Path, env: dict[str, str] | None = None) -> Config:
    env = dict(os.environ) if env is None else env
    with path.open(encoding="utf-8") as stream:
        try:
            raw = yaml.safe_load(stream)
        except yaml.YAMLError:
            raise ValueError("sections.yaml 的 YAML 语法无效") from None
    if not isinstance(raw, dict) or not isinstance(raw.get("sections"), list):
        raise ValueError("sections.yaml 必须包含 sections 数组")
    sections = []
    for i, entry in enumerate(raw["sections"]):
        if not isinstance(entry, dict):
            raise ValueError("每个板块须为对象")
        name = str(entry.get("name", "")).strip()
        if not name or any(s.name == name for s in sections):
            raise ValueError("板块名称不能为空或重复")
        keywords = entry.get("keywords", [])
        if not isinstance(keywords, list) or any(not isinstance(w, str) or not w.strip("+! ") for w in keywords):
            raise ValueError(f"板块 {name} 的 keywords 须为非空字符串数组")
        sources = []
        entries = entry.get("sources", [])
        if not isinstance(entries, list):
            raise ValueError(f"板块 {name} 的 sources 须为数组")
        for item in entries:
            if not isinstance(item, dict):
                raise ValueError(f"板块 {name} 的每个信源须为对象")
            if not item.get("enabled", True):
                continue
            kind = item.get("kind", "rss")
            address = expand(str(item.get("url" if kind == "rss" else "platform", "")), env)
            is_x = bool(item.get("is_x", False)) or "/twitter/" in address
            if is_x and "${" in address:
                LOG.info("X 信源未配置 List ID，跳过：%s", item.get("name", name))
                continue
            if kind not in {"rss", "newsnow", "trendradar_hot"} or not address or (kind == "rss" and not http_url(address)):
                raise ValueError(f"板块 {name} 的信源类型或地址无效")
            sources.append(Source(str(item.get("name", address if kind != "rss" else name)), kind,
                                  address, bool(item.get("first_party", False)), is_x,
                                  int(item.get("max_age_hours", 72))))
        limit = int(entry.get("max_items", 4))
        if limit < 1:
            raise ValueError(f"板块 {name} 的 max_items 必须大于零")
        sections.append(Section(name, int(entry.get("priority", i)), limit,
                                tuple(w.strip() for w in keywords), tuple(sources)))
    settings = raw.get("settings", {})
    if not isinstance(settings, dict):
        raise ValueError("settings 须为对象")
    config = Config(sorted(sections, key=lambda s: s.priority),
                    int(settings.get("max_candidates", 80)), int(settings.get("per_source_limit", 20)))
    if not sections or config.max_candidates < 1 or config.per_source_limit < 1:
        raise ValueError("至少需要一个板块，采集数量须大于零")
    return config


@dataclass
class Candidate:
    title: str
    url: str
    source: str
    snippet: str = ""
    images: list[str] = field(default_factory=list)
    first_party: bool = False
    hints: list[str] = field(default_factory=list)
    id: str = ""
    body: str = ""
    published_at: str = ""


@dataclass
class Settings:
    llm_url: str = ""
    llm_key: str = ""
    llm_model: str = ""
    cloud_url: str = ""
    admin_user: str = "admin"
    admin_password: str = ""
    proxy: str = ""
    cloud_proxy: str = ""
    newsnow_url: str = "https://newsnow.busiyi.world/api/s"
    schedule: str = "21:15"

    @classmethod
    def from_env(cls) -> Settings:
        return cls(*(os.getenv(k, default) for k, default in [
            ("LLM_BASE_URL", ""), ("LLM_API_KEY", ""), ("LLM_MODEL", ""),
            ("LUNARVOW_BASE_URL", ""), ("LUNARVOW_ADMIN_USERNAME", "admin"),
            ("LUNARVOW_ADMIN_PASSWORD", ""), ("BRIEFING_HTTP_PROXY", ""),
            ("LUNARVOW_HTTP_PROXY", ""), ("NEWSNOW_API_URL", "https://newsnow.busiyi.world/api/s"),
            ("BRIEFING_SCHEDULE", "21:15")]))
