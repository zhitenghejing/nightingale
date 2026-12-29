#!/usr/bin/env python3
"""Configure a single SNMP/SSH Categraf and its private preview bridge."""

import argparse
import base64
import hmac
import http.client
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import ipaddress
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import tomllib
from urllib.parse import urlsplit

PROVIDER = "/v1/n9e/collection/configs"
WRITER = "/prometheus/v1/write"
HEARTBEAT = "/v1/n9e/heartbeat"
HOST_INPUTS = ("cpu", "disk", "mem", "net", "netstat", "processes", "system")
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


def create_config(name, endpoint, provider, writer, output, *, remote_only=False):
    endpoint = private_endpoint(endpoint)
    if not name.strip():
        raise ValueError("collector name must match the registered agent identity")

    def q(value):
        return json.dumps(value, ensure_ascii=False)

    heartbeat = "enable = false" if remote_only else f"""enable = true
url = {q(endpoint + HEARTBEAT)}
interval = 10
basic_auth_user = {q(writer["username"])}
basic_auth_pass = {q(writer["password"])}
timeout = 5000"""
    contents = f"""[global]
hostname = {q(name)}
interval = 1
providers = {q(["http"] if remote_only else ["local", "http"])}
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
{heartbeat}

[ibex]
enable = false
"""
    output.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    # Device inputs come from the single HTTP snapshot. Only seed local
    # host metrics here, preserving any operator-tuned input intervals.
    if not remote_only:
        for plugin in HOST_INPUTS:
            folder = output.parent / f"input.{plugin}"
            folder.mkdir(mode=0o700, exist_ok=True)
            path = folder / f"{plugin}.toml"
            if not path.exists():
                with path.open("x") as handle:
                    path.chmod(0o600)
                    handle.write("interval = 15\n")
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


def docker_command(instance, directory, name, image, uid, gid, endpoint, provider, writer, *, remote_only=False):
    """Recreate a registered preview collector without changing its configuration."""
    backend_port(instance)
    if uid <= 0 or gid <= 0 or not re.fullmatch(r"sha256:[0-9a-f]{64}", image):
        raise ValueError("use a non-root account and a pinned local Docker image ID")
    directory = directory.resolve()
    binary = directory / "categraf"
    conf = directory / "conf"
    path = conf / "config.toml"
    if not binary.is_file() or not os.access(binary, os.X_OK) or path.stat().st_mode & 0o077:
        raise ValueError("collector requires an executable categraf and private config.toml")
    config = tomllib.loads(path.read_text())
    endpoint = private_endpoint(endpoint)

    def matches(section, url_key, route, account):
        return (section.get(url_key) == endpoint + route
                and section.get("basic_auth_user") == account["username"]
                and section.get("basic_auth_pass") == account["password"])

    writers = config.get("writers", [])
    heartbeat = config.get("heartbeat", {})
    if (not matches(config.get("http_provider", {}), "remote_url", PROVIDER, provider)
            or len(writers) != 1 or not matches(writers[0], "url", WRITER, writer)
            or heartbeat.get("enable") != (not remote_only)
            or (not remote_only and not matches(heartbeat, "url", HEARTBEAT, writer))):
        raise ValueError("collector identity or bridge changed; regenerate the private config first")

    # A non-root Docker --user loses effective NET_RAW on exec. Only setpriv
    # needs SETUID and SETPCAP. Drop both before executing Categraf.
    return [
        "docker", "run", "--detach", "--pull=never", "--name", name, "--network", "bridge",
        "--label", "n9e.preview.instance=" + instance.name, "--restart", "unless-stopped",
        "--security-opt", "no-new-privileges", "--user", f"0:{gid}",
        "--cap-drop", "ALL", "--cap-add", "NET_RAW", "--cap-add", "SETUID", "--cap-add", "SETPCAP",
        "--mount", f"type=bind,src={binary},dst=/usr/bin/categraf,readonly",
        "--mount", f"type=bind,src={conf},dst=/etc/categraf/conf,readonly",
        "--entrypoint", "/usr/bin/setpriv", image, f"--reuid={uid}", "--bounding-set=-all,+net_raw",
        "--inh-caps=-all,+net_raw", "--ambient-caps=-all,+net_raw", "--no-new-privs",
        "/usr/bin/categraf", "-configs=/etc/categraf/conf",
    ]


def bridge_handler(instance, provider_file, writer_file, *, remote_only=False):
    write_paths = {WRITER} if remote_only else {WRITER, HEARTBEAT}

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
            writer = self.command == "POST" and url.path in write_paths and not url.query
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
    parser.add_argument("--remote-only", action="store_true", help="disable host metrics and heartbeat for a remote-only collector")
    commands = parser.add_subparsers(dest="operation", required=True)
    config = commands.add_parser("config")
    config.add_argument("--name", required=True)
    config.add_argument("--output", required=True, type=Path)
    serve = commands.add_parser("serve")
    serve.add_argument("--instance", required=True, type=Path, help="worktree preview instance containing manifest.json")
    start = commands.add_parser("start", help="start a Docker collector with ICMP support")
    start.add_argument("--instance", required=True, type=Path)
    start.add_argument("--directory", required=True, type=Path, help="contains categraf and conf/config.toml")
    start.add_argument("--container", required=True, help="unique Docker container name")
    start.add_argument("--image", required=True, help="trusted local image ID with /usr/bin/setpriv")
    args = parser.parse_args()
    provider = read_account(args.provider)
    writer = read_account(args.writer)
    if args.operation == "config":
        create_config(args.name, args.endpoint, provider, writer, args.output, remote_only=args.remote_only)
        return
    if args.operation == "start":
        command = docker_command(args.instance.resolve(), args.directory, args.container, args.image,
                                 os.getuid(), os.getgid(), args.endpoint, provider, writer, remote_only=args.remote_only)
        subprocess.run(command, check=True)
        return
    endpoint = urlsplit(args.endpoint)
    instance = args.instance.resolve()
    backend_port(instance)
    handler = bridge_handler(instance, args.provider, args.writer, remote_only=args.remote_only)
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
