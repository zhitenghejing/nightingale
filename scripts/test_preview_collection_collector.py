import base64
import importlib.util
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
from pathlib import Path
import tempfile
import threading
import tomllib
import unittest
import urllib.error
import urllib.request

SCRIPT = Path(__file__).with_name("preview-collection-collector.py")
spec = importlib.util.spec_from_file_location("preview_collection_collector", SCRIPT)
collector = importlib.util.module_from_spec(spec)
spec.loader.exec_module(collector)


class PreviewCollectionCollectorTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)
        self.provider = self.account("provider", "fixture-collector")
        self.writer = self.account("writer", "fixture-writer")

    def account(self, filename, name):
        path = self.root / filename
        path.write_text(json.dumps({"username": name, "password": f"{name}-fixture-password"}))
        path.chmod(0o600)
        return path

    def server(self, handler):
        server = ThreadingHTTPServer(("127.0.0.1", 0), handler)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(thread.join, 5)
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        return server.server_port

    def test_renders_private_config(self):
        path = self.root / "conf" / "config.toml"
        provider = collector.read_account(self.provider)
        writer = collector.read_account(self.writer)
        collector.create_config("fixture", "http://127.0.0.1:30336", provider, writer, path)
        self.assertEqual(path.stat().st_mode & 0o777, 0o600)
        config = tomllib.loads(path.read_text())
        self.assertEqual(config["global"]["providers"], ["http"])
        self.assertFalse(config["global"]["print_configs"])
        self.assertEqual(config["http_provider"]["basic_auth_user"], provider["username"])
        self.assertEqual(config["writers"][0]["basic_auth_user"], writer["username"])
        with self.assertRaises(ValueError):
            collector.private_endpoint("http://8.8.8.8:30336")

    def test_bridge_isolates_accounts_and_follows_the_backend(self):
        def upstream(marker):
            class Handler(BaseHTTPRequestHandler):
                def log_message(self, *_):
                    pass

                def do_GET(self):
                    self.send_response(200)
                    self.end_headers()
                    self.wfile.write(marker + self.path.encode())

                def do_POST(self):
                    body = self.rfile.read(int(self.headers["Content-Length"]))
                    self.send_response(200)
                    self.end_headers()
                    self.wfile.write(marker + body)
            return self.server(Handler)

        def change_backend(port, role="development"):
            record = {"backendPort": port, "instance": self.root.name, "role": role}
            (self.root / "manifest.json").write_text(json.dumps(record))

        bridge = self.server(collector.bridge_handler(self.root, self.provider, self.writer))

        def request(path, account, body=None):
            secret = collector.read_account(account)
            encoded = base64.b64encode(f'{secret["username"]}:{secret["password"]}'.encode()).decode()
            req = urllib.request.Request(f"http://127.0.0.1:{bridge}" + path,
                                         data=body, headers={"Authorization": f"Basic {encoded}"})
            try:
                with urllib.request.urlopen(req, timeout=5) as response:
                    return response.status, response.read()
            except urllib.error.HTTPError as response:
                with response:
                    return response.code, response.read()

        first, second = upstream(b"first:"), upstream(b"second:")
        change_backend(first)
        route = collector.PROVIDER + "?version=older"
        self.assertEqual(request(route, self.provider), (200, b"first:" + route.encode()))
        self.assertEqual(request(route, self.writer)[0], 401)
        self.assertEqual(request(collector.WRITER, self.provider, b"metrics")[0], 401)
        self.assertEqual(request(collector.WRITER, self.writer, b"metrics"), (200, b"first:metrics"))
        self.assertEqual(request("/api/n9e/auth/login", self.writer, b"{}")[0], 404)
        change_backend(second)
        self.assertEqual(request(route, self.provider), (200, b"second:" + route.encode()))
        change_backend(first, role="stable")
        self.assertEqual(request(route, self.provider)[0], 503)


if __name__ == "__main__":
    unittest.main()
