"""Web 后端：配置/词表/运行/记录 API + 后台调度器。

登录：HTTP Basic，密码来自环境变量 WEB_PASSWORD（默认 clean115，务必修改）。
Cookie 与 AI key 只存 /config 卷里的 config.json，接口返回时只给掩码。
"""
from __future__ import annotations

import base64
import logging
import os
import random
import threading
import time
from pathlib import Path

from fastapi import FastAPI, Request
from fastapi.responses import FileResponse, JSONResponse
from fastapi.staticfiles import StaticFiles

import engine
import store

logging.basicConfig(
    level=logging.INFO,
    format="%(asctime)s %(levelname)s %(message)s",
    handlers=[logging.StreamHandler(),
              logging.FileHandler(store.CONFIG_DIR / "cleaner.log", encoding="utf-8")]
    if store.CONFIG_DIR.exists() else [logging.StreamHandler()],
)
log = logging.getLogger("clean115.web")

WEB_PASSWORD = os.environ.get("WEB_PASSWORD", "clean115")
STATIC_DIR = Path(__file__).with_name("static")

app = FastAPI(title="clean115")

_state = {"running": False, "last_run_at": 0, "last_summary": None, "last_error": ""}
_run_lock = threading.Lock()


@app.middleware("http")
async def basic_auth(request: Request, call_next):
    if request.url.path.startswith("/api") or request.url.path == "/":
        auth = request.headers.get("authorization", "")
        ok = False
        if auth.startswith("Basic "):
            try:
                user, _, pwd = base64.b64decode(auth[6:]).decode("utf-8").partition(":")
                ok = pwd == WEB_PASSWORD
            except Exception:
                ok = False
        if not ok:
            return JSONResponse(
                {"detail": "需要登录"}, status_code=401,
                headers={"WWW-Authenticate": 'Basic realm="clean115"'})
    return await call_next(request)


def _mask(secret: str) -> str:
    if not secret:
        return ""
    return "••••••" + secret[-4:] if len(secret) > 4 else "••••"


def _public_config(cfg: dict) -> dict:
    out = dict(cfg)
    out["cookies_set"] = bool(cfg.get("cookies"))
    out["cookies_masked"] = _mask(cfg.get("cookies", ""))
    out["ai_key_set"] = bool(cfg.get("ai_api_key"))
    out["ai_key_masked"] = _mask(cfg.get("ai_api_key", ""))
    out["cd2_token_set"] = bool(cfg.get("cd2_token"))
    out["cd2_token_masked"] = _mask(cfg.get("cd2_token", ""))
    out.pop("cookies", None)
    out.pop("ai_api_key", None)
    out.pop("cd2_token", None)
    return out


@app.get("/")
def index():
    return FileResponse(STATIC_DIR / "index.html")


@app.get("/api/config")
def get_config():
    return _public_config(store.load_config())


@app.post("/api/config")
async def post_config(request: Request):
    body = await request.json()
    cfg = store.load_config()
    for key in ("backend", "cd2_address",
                "inbox", "library", "dry_run", "scheduler_enabled", "min_video_mb",
                "poll_seconds", "op_delay_min", "op_delay_max", "max_ops_per_run",
                "max_items_per_run", "settle_minutes", "ai_enabled", "ai_base_url",
                "ai_model"):
        if key in body:
            cfg[key] = body[key]
    # 密钥类字段：传空表示不修改
    if body.get("cookies"):
        cfg["cookies"] = body["cookies"]
    if body.get("cd2_token"):
        cfg["cd2_token"] = body["cd2_token"]
    if body.get("ai_api_key"):
        cfg["ai_api_key"] = body["ai_api_key"]
    store.save_config(cfg)
    return _public_config(cfg)


@app.get("/api/words")
def get_words():
    return store.load_config()["words"]


@app.post("/api/words")
async def post_words(request: Request):
    body = await request.json()
    cfg = store.load_config()
    words = cfg.get("words") or {}
    for key in ("ad_words", "bracket_hints", "tech_tokens"):
        if key in body and isinstance(body[key], list):
            words[key] = [str(w).strip() for w in body[key] if str(w).strip()]
    cfg["words"] = words
    store.save_config(cfg)
    return words


@app.get("/api/status")
def get_status():
    cfg = store.load_config()
    return {
        "running": _state["running"],
        "last_run_at": _state["last_run_at"],
        "last_summary": _state["last_summary"],
        "last_error": _state["last_error"],
        "scheduler_enabled": cfg.get("scheduler_enabled", False),
        "dry_run": cfg.get("dry_run", True),
        "configured": bool(cfg.get("inbox") and cfg.get("library") and (
            cfg.get("cd2_address") and cfg.get("cd2_token")
            if cfg.get("backend") == "cd2" else cfg.get("cookies"))),
    }


def _do_run(dry_run_override: bool | None = None) -> None:
    if not _run_lock.acquire(blocking=False):
        return
    _state["running"] = True
    try:
        cfg = store.load_config()
        if dry_run_override is not None:
            cfg["dry_run"] = dry_run_override
        summary = engine.run_once(cfg, on_record=store.append_history)
        _state["last_summary"] = summary
        _state["last_error"] = ""
        log.info("本轮完成：%s", summary)
    except Exception as e:
        _state["last_error"] = str(e)
        log.error("本轮停止：%s", e)
    finally:
        _state["last_run_at"] = int(time.time())
        _state["running"] = False
        _run_lock.release()


@app.post("/api/run")
async def post_run(request: Request):
    body = await request.json() if request.headers.get("content-length") else {}
    if _state["running"]:
        return {"ok": False, "detail": "正在运行中"}
    dry = body.get("dry_run")
    threading.Thread(target=_do_run, args=(dry,), daemon=True).start()
    return {"ok": True}


@app.get("/api/history")
def get_history(limit: int = 100):
    return store.read_history(limit)


@app.get("/api/dirs")
def get_dirs(ref: str = ""):
    """115 文件夹浏览（供界面点选下载/媒体库文件夹）。"""
    cfg = store.load_config()
    try:
        if cfg.get("backend") == "cd2":
            if not cfg.get("cd2_address") or not cfg.get("cd2_token"):
                return JSONResponse({"detail": "尚未配置 CD2 地址/令牌"}, status_code=400)
            from cd2 import Cd2Client

            c = Cd2Client(cfg["cd2_address"], cfg["cd2_token"])
            ref = c.resolve_dir(ref) if ref else "/"
            entries = c.list_dir(ref)
        else:
            if not cfg.get("cookies"):
                return JSONResponse({"detail": "尚未配置 Cookie"}, status_code=400)
            c = engine.Client115(cfg["cookies"])
            entries = c.list_dir(int(ref) if str(ref).isdigit() else 0)
        return [{"id": str(e["id"]), "name": e["name"]} for e in entries if e["is_dir"]]
    except Exception as e:
        return JSONResponse({"detail": str(e)}, status_code=400)


@app.get("/api/logs")
def get_logs(lines: int = 200):
    log_file = store.CONFIG_DIR / "cleaner.log"
    if not log_file.exists():
        return {"lines": []}
    content = log_file.read_text(encoding="utf-8", errors="replace").splitlines()
    return {"lines": content[-lines:]}


def _scheduler() -> None:
    while True:
        cfg = store.load_config()
        wait = int(cfg.get("poll_seconds", 1800)) + random.uniform(0, 300)
        time.sleep(wait)
        cfg = store.load_config()
        if cfg.get("scheduler_enabled") and not _state["running"]:
            _do_run()


threading.Thread(target=_scheduler, daemon=True).start()
app.mount("/static", StaticFiles(directory=STATIC_DIR), name="static")
