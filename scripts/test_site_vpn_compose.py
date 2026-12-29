"""Render example Compose files without launching any containers or reading .env."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import unittest
import tempfile
import tomllib


ROOT = Path(__file__).resolve().parents[1]


class OfflineConfigurationTests(unittest.TestCase):
    def test_manager_reuses_install_choice(self):
        with tempfile.TemporaryDirectory() as tmp:
            bundle = Path(tmp)
            shutil.copy(ROOT / "docker/offline/manage.sh", bundle)
            cli = bundle / "runtime/docker-compose"
            cli.parent.mkdir()
            cli.write_text('#!/bin/bash\nprintf "%s\\n" "$@"\n')
            cli.chmod(0o700)
            for value in ("", "off", "https://auth.zhiteng.net/realms/gva",
                          "https://auth.ztservice.cn:2443/realms/gva"):
                with self.subTest(value=value):
                    (bundle / ".env").write_text("OFFLINE_OIDC_ISSUER=" + value if value else "")
                    def run(action):
                        return subprocess.check_output(["bash", "manage.sh", action],
                                                       cwd=bundle, text=True).splitlines()
                    enabled = value.startswith("https://")
                    self.assertEqual("oidc.yaml" in run("status"), enabled)
                    self.assertEqual("python3" in run("oidc-check"), enabled)

    def test_issuer_default_override_and_isolation(self):
        issuer = "https://auth.zhiteng.net/realms/gva"
        for default, args, expected in [
            (None, [], "off"), (issuer, [], issuer), (issuer, ["off"], "off"),
            (None, [issuer], issuer), (issuer, ["http://invalid"], None),
        ]:
            with self.subTest(default=default, args=args), tempfile.TemporaryDirectory() as tmp:
                bundle = Path(tmp)
                if default:
                    (bundle / "oidc-default").write_text(default + "\n")
                (bundle / "VERSION").write_text("testonly")
                for name in ("config.template", "collector.template"):
                    (bundle / name).touch()
                shutil.copy(ROOT / "docker/offline/prepare.sh", bundle)
                data = bundle / "data"
                result = subprocess.run(["bash", "prepare.sh", str(data), "127.0.0.1", *args],
                                        cwd=bundle, capture_output=True)
                if expected is None:
                    self.assertNotEqual(result.returncode, 0)
                    self.assertFalse(data.exists())
                else:
                    self.assertEqual(result.returncode, 0)
                    self.assertTrue("OFFLINE_OIDC_ISSUER=" + expected in (bundle / ".env").read_text().splitlines())

    def test_fresh_config_uses_automatic_site_and_persistent_keys(self):
        with tempfile.TemporaryDirectory() as tmp:
            bundle = Path(tmp)
            shutil.copy(ROOT / "docker/offline/prepare.sh", bundle)
            shutil.copy(ROOT / "etc/config.toml", bundle / "config.template")
            shutil.copy(ROOT / "docker/compose-postgres/categraf/conf/config.toml", bundle / "collector.template")
            (bundle / "VERSION").write_text("testonly")
            data = bundle / "data"
            subprocess.run(["bash", "prepare.sh", str(data)], cwd=bundle, check=True)
            center = tomllib.loads((data / "config/config.toml").read_text())["Center"]
            self.assertTrue(center["SiteAccess"]["Enable"])
            self.assertFalse(center["SiteAccess"].get("SiteID"))
            self.assertFalse(center["SiteAccess"]["AllowStandaloneOIDC"])
            self.assertTrue(center["Collection"]["Enable"])
            self.assertFalse(center["Collection"]["ProviderEnable"])
            self.assertEqual(center["Collection"]["KeyFile"], "data/collection-keys.json")


@unittest.skipUnless(shutil.which("docker"), "requires Docker Compose")
class SiteVPNComposeTests(unittest.TestCase):
    def render(self, offline, relay, automatic=False, egress=False):
        files = (["docker/offline/compose.yaml"] if offline else
                 ["docker/compose-postgres/docker-compose.yaml", "docker/site-vpn/compose.yaml"])
        if relay:
            files.append("docker/offline/lan.yaml" if offline else "docker/site-vpn/lan.yaml")
        if egress:
            files.append("docker/offline/oidc.yaml")
        args = ["docker", "compose", "--env-file", "/dev/null", "--profile", "vpn", "-p", "isolated-site"]
        for file in files:
            args.extend(["-f", file])
        env = dict(PATH=os.getenv("PATH"), DATA="/srv/demo", BUILD="test", LISTEN="192.168.0.30",
                   PG_ADMIN="test", PG_APP="test", REDIS_PASS="test", N9E_SITE_VPN_NIGHTINGALE_IMAGE="test",
                   N9E_SITE_VPN_CONTROL_TARGET="10.10.12.1:30445",
                   N9E_SITE_VPN_SSO_TARGET="10.10.12.1:30446",
                   N9E_SITE_VPN_SSO_ISSUER="https://auth.example.test/realms/gva-local",
                   N9E_SITE_VPN_GVA_ORIGIN="https://gva.example.test", N9E_SITE_VPN_LAN_IP="192.168.0.30")
        if automatic:
            env = {k: v for k, v in env.items() if not k.startswith("N9E_SITE_VPN_")}
        cfg = subprocess.check_output([*args, "config", "--format", "json"], cwd=ROOT, env=env, text=True)
        return json.loads(cfg)["services"]

    def test_oidc_egress_only_changes_app_networks(self):
        for relay in (False, True):
            before = self.render(True, relay)
            after = self.render(True, relay, egress=True)
            self.assertEqual(set(before["app"]["networks"]), {"backend", "site-access"})
            self.assertIn("oidc-out", after["app"]["networks"])
            del after["app"]["networks"]["oidc-out"]
            self.assertEqual(before, after)

    def test_default_offline_pairing(self):
        services = self.render(True, False, automatic=True)
        app, vpn = services["app"], services["site-vpn"]
        self.assertEqual(vpn["image"], "local/n9e-site-vpn:test")
        self.assertEqual(vpn["user"], "0:1000")
        self.assertEqual(vpn["environment"]["N9E_SITE_VPN_SOCKET_GROUP_ACCESS"], "true")
        self.assertIn("/dev/net/tun", vpn["healthcheck"]["test"][1])
        self.assertIn(app["environment"]["N9E_SITE_VPN_SOCKET"], vpn["healthcheck"]["test"][1])
        self.assertIn("openvpn", vpn["healthcheck"]["test"][1])
        mounts = {v["target"]: v for v in app["volumes"]}
        control = mounts["/run/n9e-site-vpn"]
        self.assertTrue(control["read_only"])
        self.assertNotIn("/srv/demo/vpn-state", [v["source"] for v in app["volumes"]])
        vpn_mounts = {v["target"]: v for v in vpn["volumes"]}
        self.assertEqual(vpn_mounts["/run/n9e-site-vpn"]["source"], control["source"])
        self.assertEqual(vpn_mounts["/var/lib/n9e-site-vpn"]["source"], "/srv/demo/vpn-state")
        self.assertTrue(set(app["networks"]) & set(vpn["networks"]))
        self.assertEqual(app["environment"]["N9E_SITE_VPN_ACCESS_BIND"], "0.0.0.0:9443")
        self.assertEqual(app["environment"]["N9E_SITE_VPN_SOCKET"], "/run/n9e-site-vpn/control.sock")
        self.assertEqual(vpn["environment"]["N9E_SITE_VPN_NIGHTINGALE"], "app:9443")
        for key in ("CONTROL_TARGET", "SSO_TARGET", "SSO_ISSUER", "GVA_ORIGIN"):
            self.assertFalse(vpn["environment"].get("N9E_SITE_VPN_" + key))
        self.assertIn("NET_ADMIN", vpn["cap_add"])
        self.assertFalse(vpn.get("ports"))

    def test_internal_only_and_opt_in_lan_relay(self):
        for offline in (True, False):
            for relay in (False, True):
                with self.subTest(offline=offline, relay=relay):
                    services = self.render(offline, relay)
                    name = "app" if offline else "nightingale"
                    app, vpn = services[name], services["site-vpn"]
                    self.assertTrue(set(app["networks"]) & set(vpn["networks"]))
                    self.assertNotIn("backend", vpn["networks"])
                    self.assertNotIn(9443, [p["target"] for p in app.get("ports", [])])
                    self.assertNotIn(17443, [p["target"] for p in app.get("ports", [])])
                    self.assertEqual(app["environment"]["N9E_SITE_VPN_ACCESS_BIND"], "0.0.0.0:9443")
                    route = vpn["environment"]
                    self.assertEqual(route["N9E_SITE_VPN_NIGHTINGALE"], name + ":9443")
                    self.assertEqual(route["N9E_SITE_VPN_CONTROL_TARGET"], "10.10.12.1:30445")
                    self.assertEqual(route["N9E_SITE_VPN_SSO_TARGET"], "10.10.12.1:30446")
                    if relay:
                        self.assertEqual(route["N9E_SITE_VPN_LAN_APP"], name + ":17443")
                        self.assertEqual(vpn["ports"][0]["host_ip"], "192.168.0.30")
                        self.assertEqual(vpn["ports"][0]["published"], "443")
                        self.assertEqual(vpn["ports"][0]["target"], 17444)
                    else:
                        self.assertNotIn("N9E_SITE_VPN_LAN_TLS_BIND", route)
                        self.assertFalse(vpn.get("ports"))
