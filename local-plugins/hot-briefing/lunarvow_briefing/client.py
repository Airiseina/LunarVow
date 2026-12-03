from __future__ import annotations

import json
import logging
from datetime import datetime

import requests

from .config import Settings, http_url
from .net import endpoint, session_for
from .state import State

LOG = logging.getLogger(__name__)


class PushError(RuntimeError):
    pass


class LunarVow:
    def __init__(self, settings: Settings):
        if not http_url(settings.cloud_url) or not settings.admin_user or not settings.admin_password:
            raise PushError("请配置 LunarVow 地址及管理员账号密码")
        self.base = settings.cloud_url
        self.session = session_for(self.base, settings.cloud_proxy)
        self.session.auth = (settings.admin_user, settings.admin_password)

    def close(self):
        self.session.close()

    def csrf(self) -> str:
        response = self.session.get(endpoint(self.base, "api/auth/session"), timeout=(6, 15), allow_redirects=False)
        if response.status_code != 200:
            raise PushError(f"管理员认证失败：HTTP {response.status_code}")
        token = response.json().get("csrf_token")
        if not isinstance(token, str) or not token:
            raise PushError("认证响应没有 csrf_token")
        return token

    def push(self, payload: dict) -> dict:
        body = json.dumps(payload, ensure_ascii=False, separators=(",", ":"), allow_nan=False).encode("utf-8")
        if len(body) > 16 << 20:
            raise PushError("简报 JSON 超过云端16 MiB上限")
        for attempt in range(2):
            try:
                token = self.csrf()
                response = self.session.post(endpoint(self.base, "api/admin/briefing/ingest"), data=body,
                                             headers={"Content-Type": "application/json", "X-CSRF-Token": token},
                                             timeout=(6, 60), allow_redirects=False)
                if response.status_code == 403 or response.status_code >= 500:
                    if attempt == 0:
                        continue
                if response.status_code not in {200, 202}:
                    raise PushError(f"简报摄入失败：HTTP {response.status_code}")
                result = response.json()
                if not isinstance(result, dict) or type(result.get("run_id")) is not int or result["run_id"] <= 0 or not isinstance(result.get("state"), str):
                    raise PushError("简报摄入响应格式无效")
                if response.status_code == 200 and result.get("duplicate") is not True:
                    raise PushError("HTTP 200 响应缺少 duplicate 标记")
                return result
            except requests.RequestException:
                if attempt == 0:
                    continue  # Replay the same bytes and key, never generate another run.
                raise PushError("推送超时或连接失败；可用同一幂等键重试") from None
            except ValueError:
                raise PushError("云端返回了无法解析的 JSON") from None
        raise PushError("推送未完成")

    def reconcile(self, state: State):
        pending = state.pending()
        if not pending:
            return
        try:
            response = self.session.get(endpoint(self.base, "api/admin/briefing"), timeout=(6, 15), allow_redirects=False)
            if response.status_code != 200:
                raise PushError("送达状态暂不可查询")
            runs = {run["id"]: run for run in response.json().get("runs", []) if isinstance(run, dict) and "id" in run}
            for key, run_id, keys in pending:
                run = runs.get(run_id)
                if not run:
                    continue
                confirmed = run.get("state") in {"completed", "partial"} or any(
                    r.get("state") == "confirmed" for r in run.get("delivery_report", []) if isinstance(r, dict))
                if confirmed or run.get("state") in {"failed", "empty"}:
                    stamp = run.get("finished_at") or run.get("created_at")
                    try:
                        sent_at = datetime.fromisoformat(stamp.replace("Z", "+00:00")).timestamp() if isinstance(stamp, str) else None
                    except ValueError:
                        sent_at = None
                    state.settle(key, keys, confirmed, sent_at)
                    LOG.info("本地指纹送达核对：run=%s confirmed=%s", run_id, confirmed)
        except (requests.RequestException, ValueError, PushError, TypeError, AttributeError):
            LOG.warning("云端送达状态暂不可查询，保留待核对指纹，不影响本轮采集")

    def matches_archive(self, run_id: int, payload: dict) -> bool:
        # An idempotent 200 can be the result of a lost 202, or an older request
        # using that key. Compare the structured text archive before tracking new fingerprints.
        expected = {"title": payload["title"], "sections": [
            {"name": section["name"], "items": [{k: item[k] for k in ("title", "lead", "detail", "urls", "source")}
                                                for item in section["items"]]}
            for section in payload["sections"]]}
        try:
            response = self.session.get(endpoint(self.base, "api/admin/briefing"), timeout=(6, 15), allow_redirects=False)
            if response.status_code != 200:
                return False
            return any(run.get("id") == run_id and run.get("summary_json") == expected
                       for run in response.json().get("runs", []) if isinstance(run, dict))
        except (requests.RequestException, ValueError, AttributeError, TypeError):
            LOG.warning("重复提交已被云端接收，暂不登记无法核对的新闻指纹")
            return False
