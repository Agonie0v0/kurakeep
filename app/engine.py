"""115 清洗入库引擎（由命令行版 main.py 改造）：供 Web 后端调用。

run_once(cfg, on_record) 跑一轮，返回汇总 dict；每个资源处理完通过
on_record 回调写一条历史记录。AI 顾问只在两种情况被调用：
1) 多个合格视频体积接近（第二名 ≥ 第一名的 70%），规则分不清正片；
2) 规则洗出的标题太弱（主体不足 4 个字）。
AI 返回无效/失败时一律回退规则结果。
"""
from __future__ import annotations

import logging
import os
import random
import time

from cleaner import choose_title_source, clean_title, is_video

log = logging.getLogger("clean115")


class StopRun(Exception):
    """接口异常/风控迹象：立即停止本轮。"""


class Pacer:
    """写操作限速器：随机停顿 + 每轮操作数上限。"""

    def __init__(self, delay_min: float, delay_max: float, max_ops: int, dry_run: bool):
        self.delay_min, self.delay_max = delay_min, delay_max
        self.max_ops, self.ops = max_ops, 0
        self.dry_run = dry_run

    def act(self, what: str) -> None:
        self.ops += 1
        if self.ops > self.max_ops:
            raise StopRun(f"本轮写操作已达上限 {self.max_ops}，剩余留到下一轮")
        if self.dry_run:
            log.info("[DRY] %s", what)
            return
        delay = random.uniform(self.delay_min, self.delay_max)
        log.info("%s（停顿 %.1fs）", what, delay)
        time.sleep(delay)


class Client115:
    """p115client 的薄封装：只用到列目录/建夹/改名/移动/删除。"""

    def __init__(self, cookies: str):
        from p115client import P115Client

        self.client = P115Client(cookies, app="web")

    @staticmethod
    def _check(resp: dict, what: str) -> dict:
        if not isinstance(resp, dict) or not resp.get("state"):
            raise StopRun(f"{what} 失败，接口返回异常：{str(resp)[:200]}")
        return resp

    def resolve_dir(self, ref) -> int:
        if str(ref).isdigit():
            return int(ref)
        from p115client.tool import dir_getid

        cid = dir_getid(self.client, str(ref))
        if not cid:
            raise StopRun(f"找不到文件夹路径：{ref}")
        return int(cid)

    def list_dir(self, cid: int) -> list[dict]:
        from p115client.tool import iterdir

        entries = []
        for a in iterdir(self.client, cid):
            fid = a.get("id") or a.get("cid") or a.get("file_id")
            entries.append(
                {
                    "id": int(fid),
                    "name": a.get("name") or "",
                    "is_dir": bool(a.get("is_dir")),
                    "size": int(a.get("size") or 0),
                    "mtime": a.get("mtime") or a.get("time") or 0,
                }
            )
        return entries

    def mkdir(self, name: str, pid: int, pacer: Pacer) -> int:
        pacer.act(f"建文件夹：{name}")
        if pacer.dry_run:
            return -1
        resp = self._check(self.client.fs_mkdir(name, pid=pid), "建文件夹")
        data = resp.get("data") or {}
        for key in ("cid", "id", "file_id"):
            if data.get(key):
                return int(data[key])
        for e in self.list_dir(pid):
            if e["is_dir"] and e["name"] == name:
                return e["id"]
        raise StopRun(f"建文件夹 {name} 后找不到它的 id")

    def rename(self, fid: int, new_name: str, pacer: Pacer) -> None:
        pacer.act(f"改名：#{fid} → {new_name}")
        if not pacer.dry_run:
            self._check(self.client.fs_rename([(fid, new_name)]), "改名")

    def move(self, fid: int, target_pid: int, pacer: Pacer) -> None:
        pacer.act(f"移动：#{fid} → 文件夹 #{target_pid}")
        if not pacer.dry_run:
            self._check(self.client.fs_move(fid, pid=target_pid), "移动")

    def delete(self, fids: list[int], pacer: Pacer, what: str) -> None:
        if not fids:
            return
        pacer.act(f"删除{what}：{len(fids)} 项")
        if not pacer.dry_run:
            self._check(self.client.fs_delete(fids), "删除")


def collect_resource(c, entry: dict, depth: int = 0) -> list[dict]:
    if not entry["is_dir"]:
        return [entry]
    if depth > 6:
        raise StopRun(f"文件夹嵌套过深（>6 层），跳过本轮：{entry['name']}")
    files: list[dict] = []
    for sub in c.list_dir(entry["id"]):
        if sub["is_dir"]:
            files.extend(collect_resource(c, sub, depth + 1))
        else:
            files.append(sub)
    return files


def _pick_main(files: list[dict], min_bytes: int, advisor) -> tuple[dict | None, bool]:
    """返回 (主视频, 是否用了AI)。"""
    videos = [f for f in files
              if is_video(f["name"]) and int(f.get("size") or 0) >= min_bytes]
    if not videos:
        return None, False
    videos.sort(key=lambda f: int(f.get("size") or 0), reverse=True)
    if advisor is not None and len(videos) >= 2:
        largest = int(videos[0].get("size") or 0)
        second = int(videos[1].get("size") or 0)
        if largest and second >= 0.7 * largest:  # 体积接近，规则分不清
            idx = advisor.pick_main_index(videos[:5])
            if idx is not None:
                return videos[idx], True
    return videos[0], False


def process_resource(c, entry: dict, library_cid: int, library_dirs: dict,
                     cfg: dict, pacer: Pacer, advisor, on_record) -> None:
    name = entry["name"]
    files = collect_resource(c, entry) if entry["is_dir"] else [entry]
    record = {"ts": int(time.time()), "original": name, "ai_used": False,
              "title": "", "kept": "", "deleted": [], "kind": ""}

    settle = cfg["settle_minutes"] * 60
    newest = max((int(f.get("mtime") or 0) for f in files), default=0)
    if newest and time.time() - newest < settle:
        log.info("跳过（还在更新中）：%s", name)
        record["kind"] = "skipped_settling"
        on_record(record)
        return

    min_bytes = cfg["min_video_mb"] * 1024 * 1024
    main, ai_used = _pick_main(files, min_bytes, advisor)
    record["ai_used"] = ai_used
    if main is None:
        log.info("整包无合格视频，删除整个资源：%s", name)
        c.delete([entry["id"]], pacer, f"无正片资源 {name}")
        record["kind"] = "deleted_no_video"
        record["deleted"] = [f["name"] for f in files]
        on_record(record)
        return

    raw_title = choose_title_source(name if entry["is_dir"] else None, main["name"])
    title = clean_title(raw_title, words=cfg.get("words"))

    # 标题太弱（去掉日期前缀后主体 <4 字）→ 请 AI 顾问重提
    core = title[11:].strip() if len(title) > 11 and title[4] == "-" and title[:4].isdigit() else title
    if advisor is not None and len(core) < 4:
        ai_title = advisor.refine_title([name, main["name"]], title)
        if ai_title:
            date_prefix = title[:11] if core != title else ""
            title = (date_prefix + ai_title) if date_prefix and not ai_title[:4].isdigit() else ai_title
            record["ai_used"] = True

    new_video_name = title + os.path.splitext(main["name"])[1].lower()
    if title in library_dirs:
        target_cid = library_dirs[title]
    else:
        target_cid = c.mkdir(title, library_cid, pacer)
        library_dirs[title] = target_cid

    if main["name"] != new_video_name:
        c.rename(main["id"], new_video_name, pacer)
    c.move(main["id"], target_cid, pacer)

    others = [f for f in files if f["id"] != main["id"]]
    c.delete([f["id"] for f in others], pacer, f"{name} 的附带文件")
    if entry["is_dir"]:
        c.delete([entry["id"]], pacer, f"源文件夹 {name}")

    record.update(kind="ingested", title=title, kept=new_video_name,
                  deleted=[f["name"] for f in others])
    on_record(record)
    log.info("入库完成：%s → %s/%s", name, title, new_video_name)


def run_once(cfg: dict, on_record=lambda r: None) -> dict:
    if not cfg.get("inbox") or not cfg.get("library"):
        raise StopRun("尚未配置下载文件夹/媒体库文件夹")

    advisor = None
    if cfg.get("ai_enabled"):
        from ai import AiAdvisor

        adv = AiAdvisor(cfg.get("ai_base_url", ""), cfg.get("ai_api_key", ""),
                        cfg.get("ai_model", ""))
        advisor = adv if adv.enabled else None

    if cfg.get("backend") == "cd2":
        if not cfg.get("cd2_address") or not cfg.get("cd2_token"):
            raise StopRun("CD2 后端缺少地址或 API 令牌")
        from cd2 import Cd2Client

        c = Cd2Client(cfg["cd2_address"], cfg["cd2_token"])
    else:
        cookies = cfg.get("cookies") or os.environ.get("CLEAN115_COOKIES", "")
        if not cookies:
            raise StopRun("缺少 115 Cookie")
        c = Client115(cookies)
    inbox_cid = c.resolve_dir(cfg["inbox"])
    library_cid = c.resolve_dir(cfg["library"])
    pacer = Pacer(cfg["op_delay_min"], cfg["op_delay_max"],
                  cfg["max_ops_per_run"], cfg["dry_run"])
    library_dirs = {e["name"]: e["id"] for e in c.list_dir(library_cid) if e["is_dir"]}

    entries = c.list_dir(inbox_cid)
    summary = {"entries": len(entries), "processed": 0, "ai_calls": 0,
               "ai_failures": 0, "dry_run": cfg["dry_run"]}
    log.info("下载文件夹共 %d 个顶层条目，本轮最多处理 %d 个",
             len(entries), cfg["max_items_per_run"])
    for entry in entries:
        if summary["processed"] >= cfg["max_items_per_run"]:
            log.info("本轮条数已达上限，剩余留到下一轮")
            break
        try:
            process_resource(c, entry, library_cid, library_dirs, cfg, pacer,
                             advisor, on_record)
            summary["processed"] += 1
        except StopRun:
            raise
        except Exception as e:
            log.warning("处理 %s 出错，跳过：%s", entry["name"], e)
    if advisor is not None:
        summary["ai_calls"] = advisor.calls
        summary["ai_failures"] = advisor.failures
    return summary
