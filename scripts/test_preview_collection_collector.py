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
        self.assertEqual(config["global"]["providers"], ["local", "http"])
        self.assertEqual(config["global"]["hostname"], "fixture")
        self.assertFalse(config["global"]["print_configs"])
        self.assertEqual(config["http_provider"]["basic_auth_user"], provider["username"])
        self.assertEqual(len(config["writers"]), 1)
        self.assertEqual(config["writers"][0]["basic_auth_user"], writer["username"])
        self.assertTrue(config["heartbeat"]["enable"])
        self.assertEqual(config["heartbeat"]["url"], "http://127.0.0.1:30336/v1/n9e/heartbeat")
        self.assertEqual(config["heartbeat"]["basic_auth_user"], writer["username"])
        self.assertEqual(config["heartbeat"]["basic_auth_pass"], writer["password"])
        self.assertEqual({p.name for p in path.parent.glob("input.*")},
                         {"input." + name for name in ("cpu", "disk", "mem", "net", "netstat", "processes", "system")})
        local = path.parent / "input.cpu" / "cpu.toml"
        self.assertEqual(tomllib.loads(local.read_text()), {"interval": 15})
        local.write_text("interval = 30\n")
        collector.create_config("fixture", "http://127.0.0.1:30336", provider, writer, path)
        self.assertEqual(tomllib.loads(local.read_text()), {"interval": 30})
        with self.assertRaises(ValueError):
            collector.private_endpoint("http://8.8.8.8:30336")

    def test_remote_only_does_not_create_a_host(self):
        path = self.root / "remote" / "config.toml"
        collector.create_config("remote", "http://127.0.0.1:30336", collector.read_account(self.provider),
                                collector.read_account(self.writer), path, remote_only=True)
        config = tomllib.loads(path.read_text())
        self.assertEqual(config["global"]["providers"], ["http"])
        self.assertFalse(config["heartbeat"]["enable"])
        self.assertEqual(list(path.parent.glob("input.*")), [])

    def test_docker_collector_drops_to_nonroot_with_only_net_raw(self):
        endpoint = "http://172.18.0.1:30336"
        provider = collector.read_account(self.provider)
        writer = collector.read_account(self.writer)
        directory = self.root / "collector"
        binary = directory / "categraf"
        config = directory / "conf" / "config.toml"
        collector.create_config("fixture", endpoint, provider, writer, config)
        binary.touch(mode=0o700)
        manifest = self.root / "manifest.json"
        record = {"backendPort": 30123, "instance": self.root.name, "role": "development"}
        manifest.write_text(json.dumps(record))
        image = "sha256:" + "a" * 64

        def command(uid=1234):
            return collector.docker_command(self.root, directory, "fixture", image, uid, 2345,
                                            endpoint, provider, writer)

        args = command()
        self.assertIn("n9e.preview.instance=" + self.root.name, args)
        self.assertIn("no-new-privileges", args)
        self.assertNotIn("--privileged", args)
        self.assertEqual(args[args.index("--user") + 1], "0:2345")
        self.assertEqual(args[args.index("--cap-drop") + 1], "ALL")
        self.assertEqual([args[i+1] for i, arg in enumerate(args) if arg == "--cap-add"],
                         ["NET_RAW", "SETUID", "SETPCAP"])
        self.assertEqual(args[args.index("--entrypoint"):], [
            "--entrypoint", "/usr/bin/setpriv", image, "--reuid=1234", "--bounding-set=-all,+net_raw",
            "--inh-caps=-all,+net_raw", "--ambient-caps=-all,+net_raw", "--no-new-privs",
            "/usr/bin/categraf", "-configs=/etc/categraf/conf"])
        self.assertEqual([args[i+1] for i, arg in enumerate(args) if arg == "--mount"], [
            f"type=bind,src={binary},dst=/usr/bin/categraf,readonly",
            f"type=bind,src={config.parent},dst=/etc/categraf/conf,readonly"])
        self.assertNotIn("fixture-password", " ".join(args))
        with self.assertRaises(ValueError):
            command(uid=0)
        provider["password"] = "rotated"
        with self.assertRaises(ValueError):
            command()
        provider.update(collector.read_account(self.provider))
        manifest.write_text(json.dumps(dict(record, role="stable")))
        with self.assertRaises(ValueError):
            command()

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

        def request(path, account, body=None, port=bridge):
            secret = collector.read_account(account)
            encoded = base64.b64encode(f'{secret["username"]}:{secret["password"]}'.encode()).decode()
            req = urllib.request.Request(f"http://127.0.0.1:{port}" + path,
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
        self.assertEqual(request(collector.HEARTBEAT, self.writer, b"host"), (200, b"first:host"))
        self.assertEqual(request(collector.HEARTBEAT, self.provider, b"host")[0], 401)
        self.assertEqual(request(collector.HEARTBEAT, self.writer)[0], 404)
        self.assertEqual(request(collector.HEARTBEAT + "?x=1", self.writer, b"host")[0], 404)
        remote = self.server(collector.bridge_handler(self.root, self.provider, self.writer, remote_only=True))
        self.assertEqual(request(collector.HEARTBEAT, self.writer, b"host", remote)[0], 404)
        self.assertEqual(request(collector.WRITER, self.writer, b"metrics", remote)[0], 200)
        self.assertEqual(request("/api/n9e/auth/login", self.writer, b"{}")[0], 404)
        change_backend(second)
        self.assertEqual(request(route, self.provider), (200, b"second:" + route.encode()))
        self.assertEqual(request(collector.HEARTBEAT, self.writer, b"host"), (200, b"second:host"))
        change_backend(first, role="stable")
        self.assertEqual(request(route, self.provider)[0], 503)


if __name__ == "__main__":
    unittest.main()
