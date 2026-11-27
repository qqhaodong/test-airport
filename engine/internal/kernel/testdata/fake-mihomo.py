#!/usr/bin/env python3
"""测试用 fake mihomo：只为验证「配置生成 → 进程启动 → 就绪 → 回环代理可用」链路。

它做三件事：
  1. 从 `-f` 指定的配置里读出 `mixed-port`；
  2. 在该回环端口上提供 HTTP CONNECT 代理（mihomo 的 mixed-port 语义）；
  3. 收到 SIGTERM 就退出。

它不是 mihomo，不会解析节点协议，也不出网——只在测试里扮演「一个行为可预期的内核」。
"""
import os
import re
import signal
import socket
import sys
import threading
import time

# FAKE_MIHOMO_HANG=1 时只接受连接、读完请求就不回应：
# 供「父进程退出时清理运行中内核」的集成测试使用，让探测真的卡在运行中，
# 而不是几百毫秒就自己跑完（那样内核会被正常回收，测试就失去意义）。
HANG = os.environ.get("FAKE_MIHOMO_HANG") == "1"


def read_port(config_path: str) -> int:
    with open(config_path, "r", encoding="utf-8") as handle:
        text = handle.read()
    match = re.search(r"mixed-port:\s*(\d+)", text)
    if not match:
        print("fake-mihomo: 配置里没有 mixed-port", file=sys.stderr)
        raise SystemExit(2)
    return int(match.group(1))


def pipe(source: socket.socket, target: socket.socket) -> None:
    try:
        while True:
            data = source.recv(65536)
            if not data:
                break
            target.sendall(data)
    except OSError:
        pass
    finally:
        try:
            target.shutdown(socket.SHUT_WR)
        except OSError:
            pass


def handle(client: socket.socket) -> None:
    upstream = None
    try:
        header = b""
        while b"\r\n\r\n" not in header:
            chunk = client.recv(4096)
            if not chunk:
                return
            header += chunk
            if len(header) > 65536:
                return
        if HANG:
            # 不回应 CONNECT：探测一直在等（受各自超时约束），任务保持 running。
            while True:
                time.sleep(0.5)
        request_line = header.split(b"\r\n", 1)[0].decode("latin-1")
        parts = request_line.split()
        if len(parts) < 2 or parts[0].upper() != "CONNECT":
            client.sendall(b"HTTP/1.1 405 Method Not Allowed\r\n\r\n")
            return
        host, _, port = parts[1].rpartition(":")
        upstream = socket.create_connection((host, int(port)), timeout=5)
        client.sendall(b"HTTP/1.1 200 Connection Established\r\n\r\n")
        left = threading.Thread(target=pipe, args=(client, upstream), daemon=True)
        left.start()
        pipe(upstream, client)
        left.join(timeout=2)
    except OSError:
        try:
            client.sendall(b"HTTP/1.1 502 Bad Gateway\r\n\r\n")
        except OSError:
            pass
    finally:
        for sock in (client, upstream):
            if sock is not None:
                try:
                    sock.close()
                except OSError:
                    pass


def main() -> int:
    args = sys.argv[1:]
    config_path = ""
    for index, arg in enumerate(args):
        if arg == "-f" and index + 1 < len(args):
            config_path = args[index + 1]
    if not config_path:
        print("fake-mihomo: 缺少 -f 配置", file=sys.stderr)
        return 2

    port = read_port(config_path)
    listener = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    listener.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    listener.bind(("127.0.0.1", port))
    listener.listen(16)
    print(f"fake-mihomo: listening 127.0.0.1:{port}", flush=True)

    def stop(*_args):
        try:
            listener.close()
        finally:
            raise SystemExit(0)

    signal.signal(signal.SIGTERM, stop)
    while True:
        try:
            client, _ = listener.accept()
        except OSError:
            return 0
        threading.Thread(target=handle, args=(client,), daemon=True).start()


if __name__ == "__main__":
    raise SystemExit(main())
