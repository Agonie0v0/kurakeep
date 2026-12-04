"""clean115 初版测试：清洗规则 + 引擎流程（假客户端）+ AI 回退。

运行：cd app && python3 -m unittest test_app -v
"""
import sys
import time
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from cleaner import clean_title, default_words, is_video, pick_main_video  # noqa: E402
import engine  # noqa: E402

MB = 1024 * 1024
CFG = dict(dry_run=True, min_video_mb=50, settle_minutes=10, words=None,
           op_delay_min=0, op_delay_max=0, max_ops_per_run=60)


class TestCleanTitle(unittest.TestCase):
    def test_domain_and_forum_removed(self):
        t = clean_title("[某某论坛发布] 糖心Vlog 小猫咪的日常 2024.05.01 www.abc123.com.mp4")
        self.assertNotIn(".com", t)
        self.assertNotIn("论坛", t)
        self.assertTrue(t.startswith("2024-05-01"), t)

    def test_date_not_misparsed(self):
        t = clean_title("主播小美 2023-12-31 直播回放.mp4")
        self.assertTrue(t.startswith("2023-12-31"), t)

    def test_custom_words(self):
        w = default_words()
        w["ad_words"] = w["ad_words"] + ["夜店邂逅"]
        self.assertNotIn("夜店邂逅", clean_title("国产剧情 夜店邂逅.mp4", words=w))
        self.assertIn("夜店邂逅", clean_title("国产剧情 夜店邂逅.mp4"))

    def test_pick_main(self):
        files = [{"name": "广告.mp4", "size": 5 * MB},
                 {"name": "正片.mp4", "size": 900 * MB}]
        self.assertEqual(pick_main_video(files, 50 * MB)["name"], "正片.mp4")
        self.assertTrue(is_video("a.MKV"))
        self.assertFalse(is_video("a.srt"))


class FakeClient:
    def __init__(self, tree):
        self.tree, self.ops = tree, []

    def list_dir(self, cid):
        return list(self.tree.get(cid, []))

    def mkdir(self, name, pid, pacer):
        pacer.act("mkdir")
        self.ops.append(("mkdir", name))
        return 9001

    def rename(self, fid, n, pacer):
        pacer.act("rename")
        self.ops.append(("rename", fid, n))

    def move(self, fid, t, pacer):
        pacer.act("move")
        self.ops.append(("move", fid, t))

    def delete(self, fids, pacer, what):
        if fids:
            pacer.act("del")
            self.ops.append(("delete", tuple(fids)))


class TestFlow(unittest.TestCase):
    def _run(self, advisor=None):
        old = int(time.time()) - 3600
        tree = {1: [
            {"id": 11, "name": "广告.mp4", "is_dir": False, "size": 3 * MB, "mtime": old},
            {"id": 13, "name": "糖心 小猫咪 正片.mp4", "is_dir": False, "size": 900 * MB, "mtime": old},
            {"id": 14, "name": "字幕.srt", "is_dir": False, "size": 5000, "mtime": old},
        ]}
        entry = {"id": 1, "name": "糖心 小猫咪 2024.05.01 www.xx.com",
                 "is_dir": True, "size": 0, "mtime": old}
        fake, records = FakeClient(tree), []
        engine.process_resource(fake, entry, 200, {}, CFG,
                                engine.Pacer(0, 0, 60, True), advisor, records.append)
        return fake, records

    def test_flow(self):
        fake, records = self._run()
        kinds = [op[0] for op in fake.ops]
        self.assertEqual(kinds[0], "mkdir")
        moved = [op for op in fake.ops if op[0] == "move"][0]
        self.assertEqual(moved[1], 13)
        self.assertEqual(records[0]["kind"], "ingested")
        self.assertTrue(records[0]["title"].startswith("2024-05-01"))

    def test_ai_fallback(self):
        class NullAdvisor:
            calls, failures = 0, 0

            def pick_main_index(self, c):
                return None

            def refine_title(self, n, t):
                return None

        fake, records = self._run(advisor=NullAdvisor())
        moved = [op for op in fake.ops if op[0] == "move"][0]
        self.assertEqual(moved[1], 13)  # 规则选最大，照常工作


if __name__ == "__main__":
    unittest.main()


class TestCd2BackendShapes(unittest.TestCase):
    """CD2 后端：用假 gRPC stub 验证请求形状与令牌元数据（不连真实 CD2）。"""

    def test_request_shapes(self):
        try:
            from cd2proto import clouddrive_pb2 as pb
            from cd2 import Cd2Client
        except Exception:
            self.skipTest("grpc 依赖未安装")
        import time as _t

        def mkfile(name, path, size, is_dir=False):
            f = pb.CloudDriveFile(name=name, fullPathName=path, size=size, isDirectory=is_dir)
            f.writeTime.seconds = int(_t.time()) - 3600
            return f

        class Stub:
            def __init__(self):
                self.calls = []

            def GetSubFiles(self, req, metadata=None, timeout=None):
                self.calls.append(("list", req.path, dict(metadata)))
                yield pb.SubFilesReply(subFiles=[mkfile("包", "/d/包", 0, True)])

            def CreateFolder(self, req, metadata=None, timeout=None):
                self.calls.append(("mkdir", req.parentPath, req.folderName))
                r = pb.CreateFolderResult()
                r.folderCreated.CopyFrom(mkfile(req.folderName, "/lib/" + req.folderName, 0, True))
                r.result.success = True
                return r

            def RenameFile(self, req, metadata=None, timeout=None):
                self.calls.append(("rename", req.theFilePath, req.newName))
                return pb.FileOperationResult(success=True)

            def MoveFile(self, req, metadata=None, timeout=None):
                self.calls.append(("move", list(req.theFilePaths), req.destPath))
                return pb.FileOperationResult(success=True)

            def DeleteFiles(self, req, metadata=None, timeout=None):
                self.calls.append(("delete", list(req.path)))
                return pb.FileOperationResult(success=True)

        stub = Stub()
        c = Cd2Client("http://10.0.0.1:19798/", "TOK", stub=stub)
        self.assertEqual(c.address, "10.0.0.1:19798")
        entries = c.list_dir("/d")
        self.assertEqual(entries[0]["id"], "/d/包")
        self.assertEqual(dict(stub.calls[0][2])["authorization"], "Bearer TOK")
        pacer = engine.Pacer(0, 0, 60, False)
        self.assertEqual(c.mkdir("标题", "/lib", pacer), "/lib/标题")
        c.rename("/d/a.mp4", "b.mp4", pacer)
        c.move("/d/b.mp4", "/lib/标题", pacer)
        c.delete(["/d/x.txt"], pacer, "测试")
        kinds = [x[0] for x in stub.calls]
        self.assertEqual(kinds, ["list", "mkdir", "rename", "move", "delete"])
