#!/usr/bin/env python3
"""Configure a dedicated worktree collector and run its private HTTP bridge."""

import argparse
import base64
import hmac
import http.client
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import ipaddress
import json
from pathlib import Path
import tempfile
from urllib.parse import urlsplit

PROVIDER = "/v1/n9e/collection/configs"
WRITER = "/prometheus/v1/write"
MAX_REQUEST = 64 << 20
MAX_RESPONSE = 8 << 20


def read_account(path):
    if path.stat().st_mode & 0o077:
        raise ValueError(f"{path} must be private")
    account = json.loads(path.read_text())
    if not isinstance(account, dict) or set(account) != {"username", "password"}:
        raise ValueError(f"{path} must hold a username and password")
    if not all(isinstance(value, str) and value and "\n" not in value and "\r" not in value for value in account.values()):
        raise ValueError(f"{path} contains an invalid account")
    if ":" in account["username"]:
        raise ValueError(f"{path} contains an invalid Basic Auth username")
    return account


def private_endpoint(endpoint):
    url = urlsplit(endpoint)
    address = ipaddress.ip_address(url.hostname)
    if (url.scheme != "http" or not (address.is_private or address.is_loopback)
            or address.is_unspecified or address.is_multicast or not url.port
            or url.username or url.password or url.path not in ("", "/") or url.query or url.fragment):
        raise ValueError("collector bridge endpoint must be an explicit private IP and port")
    return endpoint.rstrip("/")


def create_config(name, endpoint, provider, writer, output):
    endpoint = private_endpoint(endpoint)
    def q(value):
        return json.dumps(value, ensure_ascii=False)
    contents = f"""[global]
hostname = {q(name)}
interval = 1
providers = ["http"]
print_configs = false

[log]
file_name = "stdout"

[http_provider]
remote_url = {q(endpoint + PROVIDER)}
basic_auth_user = {q(provider["username"])}
basic_auth_pass = {q(provider["password"])}
timeout = 5
reload_interval = 5

[writer_opt]
batch = 1000
chan_size = 10000

[[writers]]
url = {q(endpoint + WRITER)}
basic_auth_user = {q(writer["username"])}
basic_auth_pass = {q(writer["password"])}
timeout = 5000

[http]
enable = false

[heartbeat]
enable = false

[ibex]
enable = false
"""
    output.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    with tempfile.NamedTemporaryFile(mode="w", dir=output.parent, delete=False) as handle:
        handle.write(contents)
    Path(handle.name).replace(output)


def backend_port(instance):
    manifest = json.loads((instance / "manifest.json").read_text())
    port = manifest.get("backendPort")
    if (manifest.get("role") != "development" or manifest.get("instance") != instance.name
            or type(port) is not int or not 1 <= port <= 65535):
        raise ValueError("invalid development preview manifest")
    return port


def bridge_handler(instance, provider_file, writer_file):
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def reply(self, status, body=b"", content_type="application/json"):
            self.send_response(status)
            self.send_header("Content-Type", content_type)
            self.send_header("Content-Length", str(len(body)))
            self.send_header("Cache-Control", "no-store")
            if status == 401:
                self.send_header("WWW-Authenticate", 'Basic realm="preview-collector"')
            self.end_headers()
            self.wfile.write(body)

        def do_GET(self):
            self.forward()

        def do_POST(self):
            self.forward()

        def forward(self):
            url = urlsplit(self.path)
            provider = self.command == "GET" and url.path == PROVIDER
            writer = self.command == "POST" and url.path == WRITER and not url.query
            if url.scheme or url.netloc or not (provider or writer):
                self.reply(404)
                return
            if len(self.path) > 16384 or self.headers.get("Transfer-Encoding"):
                self.reply(400)
                return
            length = self.headers.get("Content-Length", "0")
            if not length.isascii() or not length.isdecimal() or len(length) > len(str(MAX_REQUEST)) or int(length) > MAX_REQUEST or (provider and int(length)):
                self.reply(413)
                return
            try:
                account = read_account(provider_file if provider else writer_file)
                expected = b"Basic " + base64.b64encode((account["username"] + ":" + account["password"]).encode())
                if not hmac.compare_digest(self.headers.get("Authorization", "").encode(), expected):
                    self.reply(401)
                    return
                port = backend_port(instance)
                self.connection.settimeout(25)
                data = self.rfile.read(int(length))
                if len(data) != int(length):
                    self.reply(400)
                    return
                headers = {key: value for key, value in self.headers.items() if key.lower() in (
                    "authorization", "content-type", "content-encoding", "x-prometheus-remote-write-version"
                )}
                connection = http.client.HTTPConnection("127.0.0.1", port, timeout=25)
                try:
                    connection.request(self.command, self.path, body=data or None, headers=headers)
                    response = connection.getresponse()
                    content_type = response.getheader("Content-Type", "application/json")
                    status = response.status
                    body = response.read(MAX_RESPONSE + 1)
                finally:
                    connection.close()
            except (OSError, ValueError, KeyError, http.client.HTTPException):
                self.reply(503)
                return
            if len(body) > MAX_RESPONSE:
                self.reply(503)
                return
            self.reply(status, body, content_type)
    return Handler


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--provider", required=True, type=Path, help="private JSON with collector ID and Provider token")
    parser.add_argument("--writer", required=True, type=Path, help="private JSON with dedicated writer account")
    parser.add_argument("--endpoint", required=True, type=private_endpoint, help="bridge URL, such as http://172.18.0.1:30336")
    commands = parser.add_subparsers(dest="operation", required=True)
    config = commands.add_parser("config")
    config.add_argument("--name", required=True)
    config.add_argument("--output", required=True, type=Path)
    serve = commands.add_parser("serve")
    serve.add_argument("--instance", required=True, type=Path, help="worktree preview instance containing manifest.json")
    args = parser.parse_args()
    provider = read_account(args.provider)
    writer = read_account(args.writer)
    if args.operation == "config":
        create_config(args.name, args.endpoint, provider, writer, args.output)
        return
    endpoint = urlsplit(args.endpoint)
    instance = args.instance.resolve()
    backend_port(instance)
    handler = bridge_handler(instance, args.provider, args.writer)
    server_class = ThreadingHTTPServer
    if ipaddress.ip_address(endpoint.hostname).version == 6:
        import socket

        class IPv6Server(ThreadingHTTPServer):
            address_family = socket.AF_INET6

        server_class = IPv6Server
    with server_class((endpoint.hostname, endpoint.port), handler) as server:
        server.serve_forever()


if __name__ == "__main__":
    main()
