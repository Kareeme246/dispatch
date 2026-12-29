package sandboxboard

const BridgeScript = `#!/usr/bin/env python3
import json
import os
import selectors
import socket
import sys

MAX_LINE = 512 * 1024

def send_host(obj):
    sys.stdout.write(json.dumps(obj, separators=(",", ":")) + "\n")
    sys.stdout.flush()

def main():
    if len(sys.argv) != 2:
        sys.exit(2)
    sock_path = sys.argv[1]
    os.makedirs(os.path.dirname(sock_path), exist_ok=True)
    try:
        os.unlink(sock_path)
    except FileNotFoundError:
        pass

    server = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    server.bind(sock_path)
    os.chmod(sock_path, 0o600)
    sock_stat = os.lstat(sock_path)
    sock_id = (sock_stat.st_dev, sock_stat.st_ino)
    server.listen(16)
    server.setblocking(False)

    sel = selectors.DefaultSelector()
    sel.register(server, selectors.EVENT_READ, data=("accept", None))
    os.set_blocking(sys.stdin.fileno(), False)
    sel.register(sys.stdin.fileno(), selectors.EVENT_READ, data=("stdin", None))

    next_id = 1
    stdin_buf = b""
    clients = {}
    client_bufs = {}
    sock_to_id = {}

    def drop_client(conn, notify_cancel):
        try:
            sel.unregister(conn)
        except Exception:
            pass
        cid = sock_to_id.pop(conn, None)
        client_bufs.pop(conn, None)
        if cid is not None:
            clients.pop(cid, None)
            if notify_cancel:
                send_host({"type": "cancel", "id": cid})
        try:
            conn.close()
        except Exception:
            pass

    try:
        while True:
            events = sel.select()
            for key, _ in events:
                kind, payload = key.data
                if kind == "accept":
                    try:
                        conn, _ = server.accept()
                    except BlockingIOError:
                        continue
                    conn.setblocking(False)
                    client_bufs[conn] = b""
                    sel.register(conn, selectors.EVENT_READ, data=("client", conn))
                elif kind == "stdin":
                    try:
                        chunk = os.read(sys.stdin.fileno(), 65536)
                    except BlockingIOError:
                        continue
                    if not chunk:
                        return
                    stdin_buf += chunk
                    while b"\n" in stdin_buf:
                        raw, stdin_buf = stdin_buf.split(b"\n", 1)
                        if not raw.strip():
                            continue
                        try:
                            msg = json.loads(raw.decode("utf-8", errors="replace"))
                        except Exception:
                            continue
                        cid = msg.get("id")
                        conn = clients.get(cid)
                        if conn is not None:
                            try:
                                conn.setblocking(True)
                                conn.sendall(raw + b"\n")
                            except Exception:
                                pass
                            drop_client(conn, False)
                elif kind == "client":
                    conn = payload
                    try:
                        chunk = conn.recv(65536)
                    except BlockingIOError:
                        continue
                    except Exception:
                        drop_client(conn, True)
                        continue
                    if not chunk:
                        drop_client(conn, True)
                        continue
                    if conn in sock_to_id:
                        continue
                    buf = client_bufs.get(conn, b"") + chunk
                    if len(buf) > MAX_LINE:
                        drop_client(conn, False)
                        continue
                    if b"\n" not in buf:
                        client_bufs[conn] = buf
                        continue
                    raw, _ = buf.split(b"\n", 1)
                    try:
                        req = json.loads(raw.decode("utf-8"))
                    except Exception:
                        drop_client(conn, False)
                        continue
                    cid = next_id
                    next_id += 1
                    clients[cid] = conn
                    sock_to_id[conn] = cid
                    client_bufs.pop(conn, None)
                    send_host({
                        "type": "req",
                        "id": cid,
                        "args": req.get("args", []),
                        "cwd": req.get("cwd", ""),
                        "reply_stdin": req.get("reply_stdin", ""),
                    })
    finally:
        for conn in list(clients.values()):
            try:
                conn.close()
            except Exception:
                pass
        try:
            server.close()
        except Exception:
            pass
        try:
            cur = os.lstat(sock_path)
            if (cur.st_dev, cur.st_ino) == sock_id:
                os.unlink(sock_path)
        except OSError:
            pass

if __name__ == "__main__":
    main()
`

const ShimScript = `#!/usr/bin/env python3
import json
import os
import signal
import socket
import sys

MAX_REPLY_BYTES = 256 * 1024

def read_reply_file(path_arg):
    if path_arg == "-":
        data = sys.stdin.buffer.read(MAX_REPLY_BYTES + 1)
    else:
        with open(path_arg, "rb") as f:
            data = f.read(MAX_REPLY_BYTES + 1)
    if len(data) > MAX_REPLY_BYTES:
        raise ValueError("reply file exceeds 256 KB limit")
    return data.decode("utf-8")

def main():
    home = os.environ.get("HOME", "")
    sock_path = os.environ.get("DISPATCH_LAVISH_SOCK") or os.path.join(home, "dispatch", "run", "lavish.sock")
    args = list(sys.argv[1:])
    reply_stdin = ""
    rewritten = []
    i = 0
    while i < len(args):
        arg = args[i]
        if arg == "--agent-reply-file" and i + 1 < len(args):
            try:
                reply_stdin = read_reply_file(args[i + 1])
            except Exception as exc:
                sys.stderr.write("lavish-axi: " + str(exc) + "\n")
                sys.exit(1)
            rewritten.extend(["--agent-reply-file", "-"])
            i += 2
            continue
        if arg.startswith("--agent-reply-file="):
            try:
                reply_stdin = read_reply_file(arg.split("=", 1)[1])
            except Exception as exc:
                sys.stderr.write("lavish-axi: " + str(exc) + "\n")
                sys.exit(1)
            rewritten.extend(["--agent-reply-file", "-"])
            i += 1
            continue
        rewritten.append(arg)
        i += 1

    sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    try:
        sock.connect(sock_path)
    except Exception:
        sys.stderr.write("lavish-axi: host board bridge is not connected yet; retry in a moment\n")
        sys.exit(1)

    def on_signal(_signum, _frame):
        try:
            sock.close()
        except Exception:
            pass
        sys.exit(130)

    signal.signal(signal.SIGINT, on_signal)
    signal.signal(signal.SIGTERM, on_signal)

    payload = {
        "args": rewritten,
        "cwd": os.getcwd(),
        "reply_stdin": reply_stdin,
    }
    try:
        sock.sendall((json.dumps(payload, separators=(",", ":")) + "\n").encode("utf-8"))
        chunks = []
        while True:
            data = sock.recv(65536)
            if not data:
                break
            chunks.append(data)
            if b"\n" in data:
                break
    finally:
        try:
            sock.close()
        except Exception:
            pass

    raw = b"".join(chunks).split(b"\n", 1)[0]
    if not raw:
        sys.stderr.write("lavish-axi: host board bridge closed before answering\n")
        sys.exit(1)
    resp = json.loads(raw.decode("utf-8", errors="replace"))
    stdout = resp.get("stdout", "")
    stderr = resp.get("stderr", "")
    if stdout:
        sys.stdout.write(stdout)
        sys.stdout.flush()
    if stderr:
        sys.stderr.write(stderr)
        sys.stderr.flush()
    sys.exit(int(resp.get("exit_code", 1)))

if __name__ == "__main__":
    main()
`

const NPXWrapperScript = `#!/bin/sh
set -eu
self_dir="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
i=1
for arg in "$@"; do
  case "$arg" in
    -y|--yes) i=$((i + 1)) ;;
    lavish-axi|lavish-axi@*)
      shift "$i"
      exec "$self_dir/lavish-axi" "$@"
      ;;
    *) break ;;
  esac
done
clean_path=""
OLD_IFS="$IFS"
IFS=":"
for dir in $PATH; do
  if [ "$dir" != "$self_dir" ]; then
    clean_path="${clean_path:+$clean_path:}$dir"
  fi
done
IFS="$OLD_IFS"
PATH="$clean_path"
export PATH
exec npx "$@"
`

const SandboxLavishSkill = `---
name: lavish
description: Open and iterate on interactive HTML artifacts via dispatch's host-managed strict-CSP Lavish bridge.
---

# Lavish Editor (Sandboxed Run)

Use ` + "`lavish-axi`" + ` directly in this sandbox. Dispatch bridges ` + "`lavish-axi`" + ` to the owning host's strict-CSP Lavish server so the reviewer can open the board in their browser (including over Tailscale) and send live feedback back to your ` + "`lavish-axi poll`" + `.

## Sandbox Rules

- Run ` + "`lavish-axi --help`" + `, ` + "`lavish-axi design`" + `, and ` + "`lavish-axi playbook <id>`" + ` for current workflow and visual guidance.
- Save HTML boards and any sibling local assets directly inside ` + "`$DISPATCH_ARTIFACT_DIR`" + ` (` + "`$HOME/dispatch/run/artifacts`" + `).
- Write self-contained inline CSS/JS and inline SVG (or local assets in ` + "`$DISPATCH_ARTIFACT_DIR`" + `). Do not rely on external CDN URLs: the host proxy enforces a strict CSP that blocks outbound browser requests.
- Start a review with ` + "`lavish-axi \"$DISPATCH_ARTIFACT_DIR/<name>.html\"`" + `, write the returned session URL to ` + "`$DISPATCH_ARTIFACT_DIR/board-url.txt`" + `, and wait for feedback with ` + "`lavish-axi poll \"$DISPATCH_ARTIFACT_DIR/<name>.html\"`" + `.
- When done without waiting for more feedback, run ` + "`lavish-axi reply \"$DISPATCH_ARTIFACT_DIR/<name>.html\" --agent-reply \"...\"`" + `. Never run ` + "`lavish-axi share`" + `, ` + "`stop`" + `, or ` + "`server`" + `.
`
