"""配置与处理记录的持久化：都放在 CONFIG_DIR（Docker 里挂载为 /config）。"""
from __future__ import annotations

import json
import os
import threading
from pathlib import Path

from cleaner import default_words

CONFIG_DIR = Path(os.environ.get("CLEAN115_CONFIG_DIR", "/config"))
CONFIG_FILE = CONFIG_DIR / "config.json"
HISTORY_FILE = CONFIG_DIR / "history.jsonl"

_lock = threading.Lock()

DEFAULT_CONFIG = {
    "backend": "115",
    "cd2_address": "",
    "cd2_token": "",
    "cookies": "",
    "inbox": "",
    "library": "",
    "dry_run": True,
    "scheduler_enabled": False,
    "min_video_mb": 50,
    "poll_seconds": 1800,
    "op_delay_min": 3,
    "op_delay_max": 8,
    "max_ops_per_run": 60,
    "max_items_per_run": 20,
    "settle_minutes": 10,
    "ai_enabled": False,
    "ai_base_url": "",
    "ai_api_key": "",
    "ai_model": "",
    "words": None,  # None 表示用 cleaner 内置默认词表
}


def load_config() -> dict:
    cfg = dict(DEFAULT_CONFIG)
    with _lock:
        if CONFIG_FILE.exists():
            try:
                cfg.update(json.loads(CONFIG_FILE.read_text(encoding="utf-8")))
            except Exception:
                pass
    if not cfg.get("words"):
        cfg["words"] = default_words()
    return cfg


def save_config(cfg: dict) -> None:
    with _lock:
        CONFIG_DIR.mkdir(parents=True, exist_ok=True)
        tmp = CONFIG_FILE.with_suffix(".tmp")
        tmp.write_text(json.dumps(cfg, ensure_ascii=False, indent=2), encoding="utf-8")
        tmp.replace(CONFIG_FILE)


def append_history(record: dict) -> None:
    with _lock:
        CONFIG_DIR.mkdir(parents=True, exist_ok=True)
        with HISTORY_FILE.open("a", encoding="utf-8") as f:
            f.write(json.dumps(record, ensure_ascii=False) + "\n")


def read_history(limit: int = 100) -> list[dict]:
    with _lock:
        if not HISTORY_FILE.exists():
            return []
        lines = HISTORY_FILE.read_text(encoding="utf-8").splitlines()
    out = []
    for line in lines[-limit:]:
        try:
            out.append(json.loads(line))
        except Exception:
            pass
    return list(reversed(out))
