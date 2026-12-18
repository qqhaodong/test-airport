#!/usr/bin/env python3
"""「真实引擎运行中取消」E2E 专用的本地确定性 fake mihomo 夹具。

它只在 127.0.0.1 上扮演 mihomo 的 mixed-port，**绝不外连**：
  - 从 `-f config.yaml` 读出 `mixed-port` 并监听；
  - 收到 CONNECT 后按模式文件决定行为：
      hang   —— 收下请求但不回任何字节，直到客户端超时/取消后关闭连接
                 （让检查任务真实停在 running，才能测「运行中取消」）；
      reject —— 直接回 `HTTP/1.1 502 Bad Gateway` 并关闭，不建立上游连接
                 （让取消后的第二个任务快速跑到终态）；
  - 任何模式都不会 `socket.create_connection` 到 CONNECT 的目标，因此
    **不会访问外部节点或探测目标**（目标主机名只被记录到日志用于核对）。
  - 收到 SIGTERM 立即退出；日志只写 pid / 端口 / 模式 / 目标 / 动作，
    不写配置里的凭据。

它不是 mihomo：不解析代理协议、不做加密、不下载、不校验任何二进制。
环境变量：
  IPCHECK_FAKE_MODE_FILE  模式文件路径，内容 `hang` 或 `reject`，缺省 hang
"""
import os
import re
import signal
import socket
import sys
import threading

MODE_FILE = os.environ.get("IPCHECK_FAKE_MODE_FILE", "")


def log(message: str) -> None:
    print(f"fake-kernel pid={os.getpid()} {message}", flush=True)


def read_port(config_path: str) -> int:
    with open(config_path, "r", encoding="utf-8") as handle:
        text = handle.read()
    match = re.search(r"mixed-port:\s*(\d+)", text)
    if not match:
        log("error: 配置里没有 mixed-port")
        raise SystemExit(2)
    return int(match.group(1))


def current_mode() -> str:
    try:
        with open(MODE_FILE, "r", encoding="utf-8") as handle:
            value = handle.read().strip()
    except OSError:
        return "hang"
    return value if value in ("hang", "reject") else "hang"


def read_request(client: socket.socket) -> str:
    header = b""
    while b"\r\n\r\n" not in header:
        chunk = client.recv(4096)
        if not chunk:
            return ""
        header += chunk
        if len(header) > 65536:
            return ""
    return header.split(b"\r\n", 1)[0].decode("latin-1", "replace")


def handle(client: socket.socket) -> None:
    try:
        client.settimeout(30)
        request_line = read_request(client)
        if not request_line:
            return
        parts = request_line.split()
        if len(parts) < 2 or parts[0].upper() != "CONNECT":
            client.sendall(b"HTTP/1.1 405 Method Not Allowed\r\nContent-Length: 0\r\n\r\n")
            return
        target = parts[1]
        mode = current_mode()
        if mode == "hang":
            log(f"target={target} mode=hang action=hold-without-upstream")
            # 一个字节都不回；客户端取消/超时会关掉连接，recv 返回 b""。
            while True:
                if not client.recv(4096):
                    break
            return
        log(f"target={target} mode=reject action=502-without-upstream")
        client.sendall(b"HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
    except (OSError, ValueError):
        pass
    finally:
        try:
            client.close()
        except OSError:
            pass


def main() -> int:
    args = sys.argv[1:]
    config_path = ""
    for index, arg in enumerate(args):
        if arg == "-f" and index + 1 < len(args):
            config_path = args[index + 1]
    if not config_path:
        log("error: 缺少 -f 配置")
        return 2

    port = read_port(config_path)
    listener = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    listener.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    listener.bind(("127.0.0.1", port))
    listener.listen(32)
    log(f"listening 127.0.0.1:{port} modeFile={MODE_FILE or '(default:hang)'}")

    def stop(*_args):
        log("signal=SIGTERM action=exit")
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
