"""Serve XiaoZhi OTA metadata, optionally with a local test image."""

import argparse
import json
import ssl
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from urllib.parse import urlsplit


def make_handler(board, version, base_url, image):
    class Handler(BaseHTTPRequestHandler):
        def send_body(self, body, content_type):
            self.send_response(200)
            self.send_header("Content-Type", content_type)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def do_POST(self):
            if self.path != "/xiaozhi/ota/":
                self.send_error(404)
                return
            try:
                size = int(self.headers.get("Content-Length", "0"))
                if not 0 < size <= 16384:
                    raise ValueError("Invalid request length")
                req = json.loads(self.rfile.read(size))
                if not isinstance(req, dict):
                    raise ValueError("Expected an object")
            except ValueError:
                self.send_error(400)
                return
            actual = req.get("board")
            if not isinstance(actual, dict) or actual.get("name") != board:
                self.send_error(403)
                return
            app = req.get("application")
            running = app.get("version") if isinstance(app, dict) else None
            if image is None and (not isinstance(running, str) or not running):
                self.send_error(400)
                return
            response = {"firmware": {
                "version": version if image is not None else running,
                "url": base_url + "/firmware.bin" if image is not None else "",
            }}
            self.send_body(json.dumps(response).encode(), "application/json")

        def do_GET(self):
            if self.path == "/healthz":
                self.send_body(b"ok", "text/plain")
                return
            if self.path != "/firmware.bin" or image is None:
                self.send_error(404)
                return
            self.send_body(image, "application/octet-stream")

    return Handler


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bind", default="127.0.0.1")
    parser.add_argument("--port", type=int, default=8443)
    parser.add_argument("--base-url", required=True)
    parser.add_argument("--cert")
    parser.add_argument("--key")
    parser.add_argument("--behind-proxy", action="store_true", help="HTTP metadata only; TLS runs at the proxy")
    parser.add_argument("--board", default="quandong-s3-dev")
    parser.add_argument("--version")
    parser.add_argument("image", type=Path, nargs="?")
    args = parser.parse_args()
    url = urlsplit(args.base_url)
    if url.scheme != "https" or not url.hostname or url.username or url.path not in ("", "/") or url.query or url.fragment:
        parser.error("--base-url must be an HTTPS origin")
    if bool(args.image) != bool(args.version):
        parser.error("--version and image must be specified together")
    if args.behind_proxy and (args.image or args.cert or args.key):
        parser.error("proxy mode serves metadata only and does not use a TLS key")
    if not args.behind_proxy and not (args.cert and args.key):
        parser.error("--cert and --key are required without --behind-proxy")
    handler = make_handler(args.board, args.version, args.base_url.rstrip("/"), args.image.read_bytes() if args.image else None)
    with HTTPServer((args.bind, args.port), handler) as server:
        if not args.behind_proxy:
            context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
            context.load_cert_chain(args.cert, args.key)
            server.socket = context.wrap_socket(server.socket, server_side=True)
        server.serve_forever()


if __name__ == "__main__":
    main()