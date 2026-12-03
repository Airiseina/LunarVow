from __future__ import annotations

import argparse
import logging
import os
import time
from datetime import datetime, timedelta
from pathlib import Path

from dotenv import load_dotenv

from .client import PushError
from .config import BJ, Settings, http_url, load_config
from .llm import LLMError
from .pipeline import run
from .state import State

ROOT = Path(__file__).resolve().parent.parent
LOG = logging.getLogger(__name__)


def schedule_times(value: str) -> list[str]:
    result = sorted(set(v.strip() for v in value.split(",") if v.strip()))
    if not 1 <= len(result) <= 2:
        raise ValueError("BRIEFING_SCHEDULE 每天应配置1～2个北京时间")
    for clock in result:
        if datetime.strptime(clock, "%H:%M").strftime("%H:%M") != clock:
            raise ValueError("调度时间须为 HH:MM")
    return result


def next_run(now: datetime, times: list[str]) -> datetime:
    options = []
    for clock in times:
        hour, minute = map(int, clock.split(":"))
        due = now.replace(hour=hour, minute=minute, second=0, microsecond=0)
        options.append(due if due > now else due + timedelta(days=1))
    return min(options)


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description="LunarVow 本地独立热点简报")
    parser.add_argument("--config", type=Path, default=ROOT / "config/sections.yaml")
    parser.add_argument("--env-file", type=Path, default=ROOT / ".env")
    parser.add_argument("--data-dir", type=Path, default=ROOT / "data")
    parser.add_argument("--output", type=Path, help="JSON/Markdown及图片预览目录")
    parser.add_argument("--once", action="store_true", help="立即运行一次；默认manual")
    parser.add_argument("--scheduled", action="store_true", help="与--once搭配，用北京时间每日幂等键")
    parser.add_argument("--dry-run", action="store_true", help="输出预览，不调用任何云端接口、不标记已推")
    parser.add_argument("--mock", action="store_true", help="用回环HTTP模拟RSS/热榜/LLM/图片，须配合--dry-run")
    args = parser.parse_args(argv)
    if args.mock and not args.dry_run:
        parser.error("--mock 只用于 --dry-run 离线验证")
    if args.scheduled and not (args.once or args.dry_run):
        parser.error("外部定时任务请使用 --once --scheduled")
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
    state = None
    try:
        if not args.mock:
            load_dotenv(args.env_file, override=False)
        config = load_config(args.config, {} if args.mock else dict(os.environ))
        state = State(args.data_dir / "briefing.sqlite3")
        output = args.output or args.data_dir / "previews"
        if args.mock:
            from .demo import demo
            with demo(config) as (mock_config, settings):
                payload = run(mock_config, settings, state, output, dry_run=True, scheduled=args.scheduled)
                return 0 if payload else 1
        settings = Settings.from_env()
        if not http_url(settings.llm_url) or not settings.llm_model or not settings.llm_key:
            raise ValueError("请配置 LLM_BASE_URL、LLM_MODEL 与 LLM_API_KEY")
        if args.once or args.dry_run:
            run(config, settings, state, output, dry_run=args.dry_run, scheduled=args.scheduled)
            return 0
        times = schedule_times(settings.schedule)
        while True:
            due = next_run(datetime.now(BJ), times)
            LOG.info("下一次北京时间：%s", due.isoformat())
            while datetime.now(BJ) < due:
                time.sleep(min(30, max(0, (due - datetime.now(BJ)).total_seconds())))
            if datetime.now(BJ) - due > timedelta(minutes=10):
                LOG.info("电脑休眠期间错过的任务已跳过")
                continue
            try:
                # Reload the single section config on every scheduled run.
                run(load_config(args.config), settings, state, output, dry_run=False, scheduled=True)
            except (PushError, LLMError, ValueError, OSError):
                LOG.error("本轮未完成，等待下一个时刻；云端cloud_fallback继续兜底")
    except KeyboardInterrupt:
        LOG.info("本地简报已停止")
    except (ValueError, OSError, PushError, LLMError) as exc:
        LOG.error("本地简报未完成：%s", str(exc))
        return 1
    finally:
        if state:
            state.close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
