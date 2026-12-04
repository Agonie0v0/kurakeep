"""国产资源文件名清洗与挑选规则（纯函数，无外部依赖，可单测）。

设计原则（按用户确认的方案）：
- 不刮削、不认番号，只做“洗名字”：剥掉网址、站点名、广告词、装饰符号，
  保留标题关键词；名字里有日期就提取出来放最前面。
- 一个资源只保留最重要的一个视频文件（体积最大的那个），其余全删。
"""
from __future__ import annotations

import re
import unicodedata

VIDEO_EXTS = {
    ".mp4", ".mkv", ".avi", ".mov", ".wmv", ".ts", ".m2ts",
    ".flv", ".webm", ".rmvb", ".mpg", ".mpeg", ".m4v", ".3gp",
}

# 引流 / 站点 / 博彩类广告词：从标题中剔除；整段括号命中则整段丢弃。
AD_WORDS = [
    "永久地址", "永久发布", "发布页", "发布站", "最新地址", "最新域名",
    "防走失", "防屏蔽", "收藏本站", "收藏不迷路", "不迷路",
    "点击进入", "点我进入", "扫码观看", "二维码",
    "加微信", "加QQ", "联系方式", "招商代理",
    "注册送", "免费注册", "首充", "娱乐城", "棋牌", "博彩",
    "体育投注", "真人视讯", "澳门", "威尼斯人",
    "独家发布", "首发发布", "转载请注明", "搬运工",
]

# 括号内容命中这些词 → 整段丢弃（多为站点/论坛名）
BRACKET_DROP_HINTS = AD_WORDS + ["论坛", "社区", "发布", "官网", ".com", ".net", ".cc"]

# 纯技术参数，不是关键词，洗掉
TECH_TOKENS = [
    "1080p", "720p", "2160p", "480p", "4k", "2k", "x264", "x265",
    "h264", "h265", "hevc", "avc", "aac", "60fps", "高清版", "超清版",
    "完整版", "未删减版", "无水印版",
]

_DOMAIN_RE = re.compile(
    r"(?:https?://)?(?:www\.)?[a-z0-9][a-z0-9\-]{1,30}\."
    r"(?:com|net|cc|xyz|top|vip|cn|io|org|site|club|info|one|app|live)\b",
    re.IGNORECASE,
)
_DATE_RE = re.compile(
    r"(20\d{2})[-年./]?(1[0-2]|0?[1-9])[-月./]?(3[01]|[12]\d|0?[1-9])日?"
)
_BRACKET_RE = re.compile(r"[【\[「『（(｟{]([^】\]」』）)｠}]*)[】\]」』）)｠}]")
_EMOJI_RE = re.compile(
    "[\U0001F000-\U0001FAFF\u2600-\u27BF\u2190-\u21FF\uFE0F\u200D]"
)
_SEP_RE = re.compile(r"[._\-—–·•|/\\:：;；,，、~～!！?？'\"“”‘’#@*＊+]+")


def _strip_ext(name: str) -> tuple[str, str]:
    idx = name.rfind(".")
    if idx > 0:
        return name[:idx], name[idx:].lower()
    return name, ""


def is_video(name: str) -> bool:
    return _strip_ext(name)[1] in VIDEO_EXTS


def extract_date(text: str) -> tuple[str | None, str]:
    """从文本中提取第一个日期，返回 (YYYY-MM-DD 或 None, 去掉日期后的文本)。"""
    m = _DATE_RE.search(text)
    if not m:
        return None, text
    y, mo, d = m.group(1), int(m.group(2)), int(m.group(3))
    date = f"{y}-{mo:02d}-{d:02d}"
    rest = (text[: m.start()] + " " + text[m.end():]).strip()
    return date, rest


def default_words() -> dict:
    return {"ad_words": list(AD_WORDS), "bracket_hints": list(BRACKET_DROP_HINTS),
            "tech_tokens": list(TECH_TOKENS)}


def clean_title(raw: str, max_len: int = 60, words: dict | None = None) -> str:
    """把一个乱文件名/文件夹名洗成可读标题。洗不出来时回退到原名（去扩展名）。"""
    w = words or default_words()
    ad_words = w.get("ad_words", AD_WORDS)
    bracket_hints = w.get("bracket_hints", BRACKET_DROP_HINTS)
    tech_tokens = w.get("tech_tokens", TECH_TOKENS)
    stem, _ = _strip_ext(raw.strip())
    original_stem = stem
    text = unicodedata.normalize("NFKC", stem)

    # 1) 网址整段去掉
    text = _DOMAIN_RE.sub(" ", text)

    # 2) 括号：命中广告/站点 → 整段丢；否则去掉括号保留内容
    def _bracket_sub(m: re.Match) -> str:
        inner = m.group(1)
        if any(h.lower() in inner.lower() for h in bracket_hints):
            return " "
        return f" {inner} "

    text = _BRACKET_RE.sub(_bracket_sub, text)

    # 3) 广告词、技术参数词
    for word in list(ad_words) + list(tech_tokens):
        text = re.sub(re.escape(word), " ", text, flags=re.IGNORECASE)

    # 4) 日期先提取（此时 . 和 - 还在，提取完再做分隔符归一化）
    date, text = extract_date(text)

    # 5) emoji 与装饰符号；分隔符统一成空格
    text = _EMOJI_RE.sub(" ", text)
    text = _SEP_RE.sub(" ", text)
    text = re.sub(r"\s+", " ", text).strip(" -")

    if not text:
        text = re.sub(r"\s+", " ", original_stem).strip()
    if date and not text.startswith(date):
        text = f"{date} {text}" if text else date
    if len(text) > max_len:
        text = text[:max_len].rstrip()
    return text


def pick_main_video(files: list[dict], min_size_bytes: int) -> dict | None:
    """files: [{name, size, ...}]。返回体积最大的合格视频；没有则 None。

    小于 min_size_bytes 的视频一律视为广告/预览，不算正片。
    """
    videos = [
        f for f in files
        if is_video(f["name"]) and int(f.get("size") or 0) >= min_size_bytes
    ]
    if not videos:
        return None
    return max(videos, key=lambda f: int(f.get("size") or 0))


GENERIC_DIR_NAMES = {
    "新建文件夹", "新建文件夾", "new folder", "下载", "download",
    "未命名", "untitled", "资源", "视频", "影片",
}


def choose_title_source(dir_name: str | None, video_name: str) -> str:
    """资源是文件夹时优先用文件夹名（通常信息量更大），通用名则用视频名。"""
    if dir_name and dir_name.strip().lower() not in GENERIC_DIR_NAMES:
        return dir_name
    return video_name
