"""A FastCGI request to a unix socket; prints the answer (runtime-it.sh)."""
import socket, struct, sys

def rec(t, rid, content):
    return struct.pack("!BBHHBx", 1, t, rid, len(content), 0) + content

def nv(k, v):
    k, v = k.encode(), v.encode()
    return bytes([len(k)]) + bytes([len(v)]) + k + v

sock, script = sys.argv[1], sys.argv[2]
params = b"".join(nv(k, v) for k, v in {"SCRIPT_FILENAME": script, "REQUEST_METHOD": "GET",
                                          "SCRIPT_NAME": "/index.php", "SERVER_PROTOCOL": "HTTP/1.1"}.items())
s = socket.socket(socket.AF_UNIX)
s.connect(sock)
s.sendall(rec(1, 1, struct.pack("!HB5x", 1, 0)) + rec(4, 1, params) + rec(4, 1, b"") + rec(5, 1, b""))
out = b""
while True:
    h = s.recv(8, socket.MSG_WAITALL)
    if len(h) < 8:
        break
    _, t, _, n, pad = struct.unpack("!BBHHBx", h)
    body = s.recv(n + pad, socket.MSG_WAITALL)[:n] if n + pad else b""
    if t == 6:
        out += body
    if t == 3:
        break
print(out.decode(errors="replace"))
