#!/usr/bin/env python3
"""A small remote cache service for jk (docs/user/remote-cache.md): protocol 0, on one machine's disk.

  CACHE_WRITE_TOKEN=<secret> CACHE_READ_TOKEN=<another> \\
    python3 remote-cache-server.py --dir /srv/jk-cache --url https://cache.example.com

It listens on 127.0.0.1:8795 for a proxy that serves --url over https: jk sends no credential over plain
http to another machine. Without --url it serves the jk of this machine alone. Whoever has the write
token decides what every reader restores. Nothing is ever deleted here: remove old files yourself.
"""
import argparse, base64, hashlib, hmac, json, os, re, secrets, tempfile, time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlsplit

INLINE = 1 << 20  # blobs from this size on go through a signed address
HASH = re.compile(r"[0-9a-f]{64}")
KEY = secrets.token_bytes(32)  # signs the addresses, for this run


class Refused(Exception):
    def __init__(self, status, code):
        self.status, self.code = status, code


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    timeout = 60

    def file(self, kind, name):
        if not isinstance(name, str) or not HASH.fullmatch(name):
            raise Refused(400, "invalid")
        return os.path.join(self.server.dir, kind, name[:2], name)

    def store(self, path, chunks, digest=None):
        """Writes chunks to path whole or not at all; a digest they do not have is refused."""
        os.makedirs(os.path.dirname(path), exist_ok=True)
        fd, tmp = tempfile.mkstemp(dir=self.server.dir)
        try:
            seen = hashlib.sha256()
            with os.fdopen(fd, "wb") as f:
                for c in chunks:
                    seen.update(c)
                    f.write(c)
            if digest and seen.hexdigest() != digest:
                raise Refused(400, "digest_mismatch")
            os.replace(tmp, path)
        except BaseException:
            os.unlink(tmp)
            raise

    def body(self):
        left = int(self.headers.get("Content-Length") or 0)
        while left > 0:
            c = self.rfile.read(min(left, 1 << 20))
            if not c:
                raise Refused(400, "cut_short")
            left -= len(c)
            yield c

    def answer(self, status, value=None):
        data = b"" if value is None else json.dumps(value).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def handle_request(self):
        try:
            url = urlsplit(self.path)
            if url.path.startswith("/o/"):
                self.blob(url.path[3:], parse_qs(url.query))
            else:
                self.api(url.path)
        except Refused as e:
            self.close_connection = True  # its body may be unread
            self.answer(e.status, {"status": e.status, "code": e.code})

    do_GET = do_POST = do_PUT = handle_request

    def log_request(self, code="-", size="-"):
        self.log_message("%s %s %s", self.command, self.path.partition("?")[0], code)  # no signature

    # The blobs' own addresses, which the signature opens: jk sends no credential here.

    def signature(self, method, hash, until):
        return hmac.new(KEY, f"{method} {hash} {until}".encode(), "sha256").hexdigest()

    def signed(self, method, hash):
        self.file("blobs", hash)
        until = int(time.time()) + 3600
        return {"hash": hash, "method": method,
                "url": f"{self.server.url}/o/{hash}?until={until}&sig={self.signature(method, hash, until)}"}

    def blob(self, hash, query):
        until, sig = query.get("until", ["0"])[0], query.get("sig", [""])[0]
        if not hmac.compare_digest(sig.encode(), self.signature(self.command, hash, until).encode()) or int(until) < time.time():
            raise Refused(403, "forbidden")
        path = self.file("blobs", hash)
        if self.command == "PUT":
            self.store(path, self.body(), hash)
            return self.answer(200)
        if not os.path.exists(path):
            raise Refused(404, "not_found")
        with open(path, "rb") as f:
            self.send_response(200)
            self.send_header("Content-Length", str(os.fstat(f.fileno()).st_size))
            self.end_headers()
            while c := f.read(1 << 20):
                self.wfile.write(c)

    # The protocol.

    def api(self, path):
        sent = self.headers.get("Authorization", "").encode()
        writer = hmac.compare_digest(sent, b"Bearer " + self.server.write)
        if not writer and not (self.server.read and hmac.compare_digest(sent, b"Bearer " + self.server.read)):
            raise Refused(401, "unauthenticated")
        if self.headers.get("JK-Protocol") != "0":
            raise Refused(400, "unsupported_protocol")
        asked = json.loads(b"".join(self.body()) or b"{}")
        hashes = [b["hash"] for b in asked.get("digests") or asked.get("blobs") or []]
        call = f"{self.command} {path}"
        if not writer and (self.command == "PUT" or "upload" in path or path == "/v0/blobs/commit"):
            raise Refused(403, "read_only")
        have = lambda h: os.path.exists(self.file("blobs", h))

        if call == "GET /v0/capabilities":
            return self.answer(200, {"protocol_versions": [0], "status": "ok", "scope": {"write": writer},
                                     "limits": {"direct_transfer_min_bytes": INLINE}})
        if call == "POST /v0/records/lookup":
            found = []
            for key in asked["keys"]:
                if os.path.exists(p := self.file("records", key)):
                    with open(p, encoding="utf-8") as f:
                        found.append({"key": key, "record": f.read()})
            return self.answer(200, {"found": found})
        if call.startswith("PUT /v0/records/"):
            p = self.file("records", path.rsplit("/", 1)[1])
            if os.path.exists(p):
                raise Refused(409, "conflict")  # the first record stays
            self.store(p, [asked["record"].encode()])
            return self.answer(204)
        if call == "POST /v0/blobs/missing":
            return self.answer(200, {"missing": [{"hash": h} for h in hashes if not have(h)]})
        if call == "POST /v0/blobs/batch-read":
            blobs = []
            for h in filter(have, hashes):
                with open(self.file("blobs", h), "rb") as f:
                    blobs.append({"hash": h, "data": base64.b64encode(f.read()).decode()})
            return self.answer(200, {"blobs": blobs})
        if call == "POST /v0/blobs/batch-upload":
            for b in asked["blobs"]:
                self.store(self.file("blobs", b["hash"]), [base64.b64decode(b["data"])], b["hash"])
            return self.answer(204)
        if call == "POST /v0/blobs/download-urls":
            return self.answer(200, {"requests": [self.signed("GET", h) for h in hashes if have(h)]})
        if call == "POST /v0/blobs/upload-urls":
            return self.answer(200, {"requests": [self.signed("PUT", h) for h in hashes]})
        if call == "POST /v0/blobs/commit":
            return self.answer(200, {"absent": [{"hash": h} for h in hashes if not have(h)]})
        raise Refused(404, "not_found")  # GET /v0/key-seed among them: this service issues none


def main():
    p = argparse.ArgumentParser(description="A small remote cache service for jk.")
    p.add_argument("--dir", required=True, help="where the cache is kept")
    p.add_argument("--url", help="the https address jk reaches it at (default: http, this machine only)")
    p.add_argument("--listen", default="127.0.0.1:8795", help="host:port (default: %(default)s)")
    a = p.parse_args()
    host, port = a.listen.rsplit(":", 1)
    server = ThreadingHTTPServer((host, int(port)), Handler)
    server.dir = os.path.abspath(a.dir)
    server.url = (a.url or f"http://{host}:{server.server_port}").rstrip("/")
    server.write = os.environ.get("CACHE_WRITE_TOKEN", "").encode()
    server.read = os.environ.get("CACHE_READ_TOKEN", "").encode()
    if not server.write:
        p.error("set CACHE_WRITE_TOKEN: a service anyone can write to lets anyone choose what your builds restore")
    os.makedirs(server.dir, mode=0o700, exist_ok=True)
    print("serving", server.dir, "at", server.url, flush=True)
    server.serve_forever()


if __name__ == "__main__":
    main()
