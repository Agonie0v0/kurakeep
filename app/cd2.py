"""CD2 后端：通过 CloudDrive2 的 gRPC API（API 令牌认证）操作 115。

与 Client115 实现同一套接口（list_dir/mkdir/rename/move/delete/resolve_dir），
区别是 CD2 用路径做标识：条目的 id 就是完整路径字符串，引擎可无感切换。
所有请求带 Authorization: Bearer <API令牌>；删除走 CD2 的 DeleteFiles，
在 115 侧同样进回收站。
"""
from __future__ import annotations

import logging

from engine import StopRun

log = logging.getLogger("clean115.cd2")


def _norm_addr(address: str) -> str:
    a = (address or "").strip()
    for prefix in ("http://", "https://"):
        if a.startswith(prefix):
            a = a[len(prefix):]
    return a.rstrip("/")


class Cd2Client:
    def __init__(self, address: str, token: str, stub=None):
        self.address = _norm_addr(address)
        self.token = token or ""
        self._metadata = [("authorization", f"Bearer {self.token}")]
        if stub is not None:
            self.stub = stub
            return
        import grpc
        from cd2proto import clouddrive_pb2_grpc

        channel = grpc.insecure_channel(self.address)
        self.stub = clouddrive_pb2_grpc.CloudDriveFileSrvStub(channel)

    # ---------- 内部 ----------
    def _call(self, func, request, what: str):
        try:
            return func(request, metadata=self._metadata, timeout=60)
        except Exception as e:  # grpc.RpcError 等
            details = ""
            try:
                details = e.details()  # type: ignore[attr-defined]
            except Exception:
                details = str(e)
            raise StopRun(f"CD2 {what} 失败：{details}")

    @staticmethod
    def _check_result(result, what: str) -> None:
        if result is not None and not result.success:
            raise StopRun(f"CD2 {what} 失败：{result.errorMessage}")

    # ---------- 与 Client115 相同的接口 ----------
    def resolve_dir(self, ref) -> str:
        path = str(ref).strip()
        if not path.startswith("/"):
            path = "/" + path
        return path.rstrip("/") or "/"

    def list_dir(self, path: str) -> list[dict]:
        from cd2proto import clouddrive_pb2

        entries = []
        replies = self._call(
            self.stub.GetSubFiles,
            clouddrive_pb2.ListSubFileRequest(path=path, forceRefresh=False),
            "列目录",
        )
        for reply in replies:
            for f in reply.subFiles:
                entries.append(
                    {
                        "id": f.fullPathName,
                        "name": f.name,
                        "is_dir": bool(f.isDirectory),
                        "size": int(f.size or 0),
                        "mtime": f.writeTime.seconds if f.HasField("writeTime") else 0,
                    }
                )
        return entries

    def mkdir(self, name: str, pid: str, pacer) -> str:
        from cd2proto import clouddrive_pb2

        pacer.act(f"建文件夹：{pid}/{name}")
        if pacer.dry_run:
            return (pid.rstrip("/") + "/" + name) if pid != "/" else "/" + name
        resp = self._call(
            self.stub.CreateFolder,
            clouddrive_pb2.CreateFolderRequest(parentPath=pid, folderName=name),
            "建文件夹",
        )
        self._check_result(resp.result, "建文件夹")
        created = resp.folderCreated.fullPathName if resp.HasField("folderCreated") else ""
        return created or ((pid.rstrip("/") + "/" + name) if pid != "/" else "/" + name)

    def rename(self, path: str, new_name: str, pacer) -> None:
        from cd2proto import clouddrive_pb2

        pacer.act(f"改名：{path} → {new_name}")
        if not pacer.dry_run:
            resp = self._call(
                self.stub.RenameFile,
                clouddrive_pb2.RenameFileRequest(theFilePath=path, newName=new_name),
                "改名",
            )
            self._check_result(resp, "改名")

    def move(self, path: str, target_dir: str, pacer) -> None:
        from cd2proto import clouddrive_pb2

        pacer.act(f"移动：{path} → {target_dir}")
        if not pacer.dry_run:
            resp = self._call(
                self.stub.MoveFile,
                clouddrive_pb2.MoveFileRequest(
                    theFilePaths=[path], destPath=target_dir,
                    conflictPolicy=clouddrive_pb2.MoveFileRequest.Rename,
                ),
                "移动",
            )
            self._check_result(resp, "移动")

    def delete(self, paths: list[str], pacer, what: str) -> None:
        from cd2proto import clouddrive_pb2

        if not paths:
            return
        pacer.act(f"删除{what}：{len(paths)} 项")
        if not pacer.dry_run:
            resp = self._call(
                self.stub.DeleteFiles,
                clouddrive_pb2.MultiFileRequest(path=list(paths)),
                "删除",
            )
            self._check_result(resp, "删除")
