"""AI 顾问：OpenAI 兼容接口（DeepSeek 等），只做分类/提取，不生成内容。

设计原则：
- 默认关闭；只发送文件名文本，绝不发送文件内容
- 提示词固定为“文件元数据整理”框架，要求只输出 JSON
- 任何失败（超时、拒答、格式不对）都返回 None，调用方自动回退纯规则
"""
from __future__ import annotations

import json
import logging
import urllib.request

log = logging.getLogger("clean115.ai")

SYSTEM_PROMPT = (
    "你是一个文件元数据整理工具的分类组件。用户在整理本地媒体文件的文件名，"
    "你的工作只是做字段提取和判断，属于文件管理任务。"
    "不要复述、扩写或评价文件名内容，只按要求输出 JSON，不要输出任何其他文字。"
    "如果无法判断，输出 {\"ok\": false}。"
)


class AiAdvisor:
    def __init__(self, base_url: str, api_key: str, model: str, timeout: float = 20.0):
        self.base_url = (base_url or "").rstrip("/")
        self.api_key = api_key or ""
        self.model = model or ""
        self.timeout = timeout
        self.calls = 0
        self.failures = 0

    @property
    def enabled(self) -> bool:
        return bool(self.base_url and self.api_key and self.model)

    def _chat_json(self, user_prompt: str) -> dict | None:
        if not self.enabled:
            return None
        body = {
            "model": self.model,
            "temperature": 0,
            "max_tokens": 300,
            "messages": [
                {"role": "system", "content": SYSTEM_PROMPT},
                {"role": "user", "content": user_prompt},
            ],
            "response_format": {"type": "json_object"},
        }
        req = urllib.request.Request(
            self.base_url + "/chat/completions",
            data=json.dumps(body).encode("utf-8"),
            headers={
                "Content-Type": "application/json",
                "Authorization": f"Bearer {self.api_key}",
            },
            method="POST",
        )
        self.calls += 1
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                data = json.loads(resp.read().decode("utf-8"))
            content = data["choices"][0]["message"]["content"]
            result = json.loads(content)
            if not isinstance(result, dict) or result.get("ok") is False:
                self.failures += 1
                return None
            return result
        except Exception as e:  # 超时/拒答/格式错误一律回退规则
            self.failures += 1
            log.info("AI 调用失败，回退规则：%s", e)
            return None

    def refine_title(self, original_names: list[str], rule_title: str) -> str | None:
        """规则洗出的标题太弱时，请 AI 从原始文件名里提取主体关键词组成标题。"""
        prompt = (
            "下面是同一个媒体资源的原始文件名列表和规则清洗出的标题。\n"
            f"原始文件名：{json.dumps(original_names, ensure_ascii=False)}\n"
            f"规则标题：{rule_title}\n"
            "请提取其中的主体关键词（人物名、系列名、主题），组成一个简洁标题，"
            "去掉网址、站点名、广告词和技术参数。只输出 JSON："
            "{\"ok\": true, \"title\": \"标题\"}，标题不超过 40 个字。"
        )
        r = self._chat_json(prompt)
        if not r:
            return None
        title = str(r.get("title") or "").strip()
        if not title or len(title) > 60 or "http" in title or ".com" in title:
            return None
        return title

    def pick_main_index(self, candidates: list[dict]) -> int | None:
        """多个视频体积接近、规则分不清正片时，按文件名语义判断。"""
        listing = [
            {"index": i, "name": c["name"], "size_mb": round(int(c.get("size") or 0) / 1048576)}
            for i, c in enumerate(candidates)
        ]
        prompt = (
            "下面是同一个资源包里的多个视频文件，其中只有一个是正片，"
            "其余可能是广告、预告或引流视频。结合文件名语义和大小判断哪个是正片。\n"
            f"文件列表：{json.dumps(listing, ensure_ascii=False)}\n"
            "只输出 JSON：{\"ok\": true, \"index\": 正片的index数字}。"
        )
        r = self._chat_json(prompt)
        if not r:
            return None
        idx = r.get("index")
        if isinstance(idx, int) and 0 <= idx < len(candidates):
            return idx
        return None
