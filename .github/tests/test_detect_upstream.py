"""Run with: python3 -m unittest discover -s .github/tests -v."""

import hashlib
import json
import os
from pathlib import Path
import shlex
import subprocess
import tempfile
import unittest


REPOSITORY = Path(__file__).resolve().parents[2]
SCRIPT = REPOSITORY / ".github/scripts/detect-upstream.sh"
DEFAULT_WECHAT_URLS = {
    "amd64": "https://dldir1v6.qq.com/weixin/Universal/Linux/WeChatLinux_x86_64.deb",
    "arm64": "https://dldir1v6.qq.com/weixin/Universal/Linux/WeChatLinux_arm64.deb",
}
ARCHES = ("amd64", "arm64")


class DetectUpstreamTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.packages_dir = tempfile.TemporaryDirectory(prefix="wechat-ci-packages-")
        cls.addClassCleanup(cls.packages_dir.cleanup)
        cls.packages = {}
        package_specs = (
            ("4.1.13.23", "base"),
            ("4.1.13.23", "rebuilt"),
            ("4.1.13.29", "latest"),
        )
        for version, variant in package_specs:
            for arch in ARCHES:
                root = Path(cls.packages_dir.name) / f"wechat-{version}-{variant}-{arch}"
                debian_dir = root / "DEBIAN"
                debian_dir.mkdir(parents=True)
                debian_dir.chmod(0o755)
                control = debian_dir / "control"
                control.write_text(
                    f"Package: wechat\nVersion: {version}\nArchitecture: {arch}\n"
                    "Maintainer: CI Tests <ci@example.invalid>\nDescription: Test package\n"
                )
                control.chmod(0o644)
                (root / "payload").write_text(f"wechat {version} {variant} {arch}\n")
                package = root.parent / (root.name + ".deb")
                subprocess.run(["dpkg-deb", "--build", str(root), str(package)], check=True, capture_output=True)
                cls.packages[version, variant, arch] = package

    def setUp(self):
        directory = tempfile.TemporaryDirectory(prefix="wechat-ci-test-")
        self.addCleanup(directory.cleanup)
        self.directory = Path(directory.name)
        self.state_path = self.directory / "upstream.env"
        self.output_path = self.directory / "output"
        self.summary_path = self.directory / "summary"
        self.rules_path = self.directory / "curl-rules.json"
        self.requests_path = self.directory / "requests.jsonl"
        self.bin_path = self.directory / "bin"
        self.bin_path.mkdir()
        fake_curl = self.bin_path / "curl"
        fake_curl.write_text("""#!/usr/bin/env python3
import json, os, pathlib, shutil, sys
args = sys.argv[1:]
url = args[-1]
with open(os.environ['FAKE_CURL_REQUESTS'], 'a') as requests:
    requests.write(json.dumps(url) + '\\n')
rules = json.loads(pathlib.Path(os.environ['FAKE_CURL_RULES']).read_text())
rule = rules.get(url, {'code': 22})
if rule.get('code', 0):
    print('curl: simulated failure for ' + url, file=sys.stderr)
    sys.exit(rule['code'])
if '-o' in args:
    shutil.copyfile(rule['path'], args[args.index('-o') + 1])
else:
    print(rule['body'])
""")
        fake_curl.chmod(0o755)
        self.rules = {}
        self.state = {}
        for arch in ARCHES:
            url = f"https://packages.example.invalid/wechat-{arch}.deb"
            self.track_wechat(arch, url, "4.1.13.23", "base")
            self.rules[url] = {"path": str(self.packages["4.1.13.23", "base", arch])}
            self.rules[DEFAULT_WECHAT_URLS[arch]] = {"path": str(self.packages["4.1.13.23", "base", arch])}
        self.state["WECHAT_LAST_CHECKED_AT"] = "2026-01-01T00:00:00Z"
        self.write_state()

    def track_wechat(self, arch, url, version, variant="base"):
        prefix = f"WECHAT_{arch.upper()}"
        self.state[prefix + "_URL"] = url
        self.state[prefix + "_VERSION"] = version
        self.state[prefix + "_SHA256"] = self.package_sha256(version, variant, arch)

    def package_sha256(self, version, variant, arch):
        return hashlib.sha256(self.packages[version, variant, arch].read_bytes()).hexdigest()

    def write_state(self):
        lines = ["# Upstream package state tracked by automation.", ""]
        for field in ("URL", "VERSION", "SHA256"):
            for arch in ("AMD64", "ARM64"):
                key = f"WECHAT_{arch}_{field}"
                lines.append(f'{key}="{self.state[key]}"')
            lines.append("")
        lines.append(f'WECHAT_LAST_CHECKED_AT="{self.state["WECHAT_LAST_CHECKED_AT"]}"')
        self.state_path.write_text("\n".join(lines) + "\n")

    def run_detection(self, overrides=None):
        self.rules_path.write_text(json.dumps(self.rules))
        self.output_path.write_text("")
        self.summary_path.write_text("")
        self.requests_path.write_text("")
        env = {key: value for key, value in os.environ.items() if not key.startswith(("WECHAT_", "GITHUB_"))}
        env.update({
            "PATH": str(self.bin_path) + os.pathsep + env["PATH"],
            "STATE_FILE": str(self.state_path),
            "GITHUB_OUTPUT": str(self.output_path),
            "GITHUB_STEP_SUMMARY": str(self.summary_path),
            "FAKE_CURL_RULES": str(self.rules_path),
            "FAKE_CURL_REQUESTS": str(self.requests_path),
        })
        env.update(overrides or {})
        self.result = subprocess.run(["bash", str(SCRIPT)], env=env, capture_output=True, text=True, timeout=15)
        self.requests = [json.loads(line) for line in self.requests_path.read_text().splitlines()]
        return self.result

    def read_state(self):
        return {
            key: shlex.split(value)[0]
            for line in self.state_path.read_text().splitlines()
            if line and not line.startswith("#")
            for key, value in [line.split("=", 1)]
        }

    def assert_success(self, changed):
        self.assertEqual(self.result.returncode, 0, self.result.stdout + self.result.stderr)
        output_text = self.output_path.read_text()
        summary_text = self.summary_path.read_text()
        state_text = self.state_path.read_text()
        self.assertIn(f"changed={str(changed).lower()}\n", output_text)
        self.assertIn(f"state_file={self.state_path}\n", output_text)
        self.assertIn(f"- Changed: `{str(changed).lower()}`\n", summary_text)
        # Ensure no stale non-WeChat keys appear in state, output, summary, or stdout.
        for text in (state_text, output_text, summary_text, self.result.stdout):
            self.assertNotIn("QQ_", text)
            self.assertNotIn("qq_", text)
        state = self.read_state()
        self.assertEqual(
            set(state.keys()),
            {
                "WECHAT_AMD64_URL",
                "WECHAT_ARM64_URL",
                "WECHAT_AMD64_VERSION",
                "WECHAT_ARM64_VERSION",
                "WECHAT_AMD64_SHA256",
                "WECHAT_ARM64_SHA256",
                "WECHAT_LAST_CHECKED_AT",
            },
        )

    def assert_wechat_package(self, arch, url, version, variant="base"):
        state = self.read_state()
        prefix = "WECHAT_" + arch.upper()
        self.assertEqual(state[prefix + "_URL"], url)
        self.assertEqual(state[prefix + "_VERSION"], version)
        self.assertEqual(state[prefix + "_SHA256"], self.package_sha256(version, variant, arch))

    def test_no_change_preserves_state_file_and_mtime(self):
        before = self.state_path.read_bytes()
        before_mtime = self.state_path.stat().st_mtime_ns
        self.run_detection()
        self.assert_success(changed=False)
        self.assertEqual(self.state_path.read_bytes(), before)
        self.assertEqual(self.state_path.stat().st_mtime_ns, before_mtime)
        for arch in ARCHES:
            self.assertNotIn(DEFAULT_WECHAT_URLS[arch], self.requests)

    def test_detects_version_and_sha256_change(self):
        for arch in ARCHES:
            tracked_url = self.state[f"WECHAT_{arch.upper()}_URL"]
            self.rules[tracked_url] = {"path": str(self.packages["4.1.13.29", "latest", arch])}
        self.run_detection()
        self.assert_success(changed=True)
        state = self.read_state()
        self.assertNotEqual(state["WECHAT_LAST_CHECKED_AT"], "2026-01-01T00:00:00Z")
        for arch in ARCHES:
            self.assert_wechat_package(arch, self.state[f"WECHAT_{arch.upper()}_URL"], "4.1.13.29", "latest")
        output_text = self.output_path.read_text()
        self.assertIn("wechat_amd64_version=4.1.13.29\n", output_text)
        self.assertIn("wechat_arm64_version=4.1.13.29\n", output_text)
        summary_text = self.summary_path.read_text()
        self.assertIn("- WeChat amd64: `4.1.13.29`\n", summary_text)
        self.assertIn("- WeChat arm64: `4.1.13.29`\n", summary_text)

    def test_detects_sha256_change_with_same_version(self):
        tracked_url = self.state["WECHAT_AMD64_URL"]
        self.rules[tracked_url] = {"path": str(self.packages["4.1.13.23", "rebuilt", "amd64"])}
        self.run_detection()
        self.assert_success(changed=True)
        self.assert_wechat_package("amd64", tracked_url, "4.1.13.23", "rebuilt")
        self.assert_wechat_package("arm64", self.state["WECHAT_ARM64_URL"], "4.1.13.23", "base")

    def test_detects_url_change_with_identical_package(self):
        override_urls = {}
        for arch in ARCHES:
            url = f"https://packages.example.invalid/mirror-wechat-{arch}.deb"
            override_urls[f"WECHAT_{arch.upper()}_URL"] = url
            self.rules[url] = {"path": str(self.packages["4.1.13.23", "base", arch])}
        self.run_detection(override_urls)
        self.assert_success(changed=True)
        for arch in ARCHES:
            self.assert_wechat_package(arch, override_urls[f"WECHAT_{arch.upper()}_URL"], "4.1.13.23", "base")
            self.assertNotIn(self.state[f"WECHAT_{arch.upper()}_URL"], self.requests)

    def test_explicit_override_failure_falls_back_to_previous_before_default(self):
        override_urls = {}
        for arch in ARCHES:
            url = f"https://packages.example.invalid/broken-override-{arch}.deb"
            override_urls[f"WECHAT_{arch.upper()}_URL"] = url
            self.rules[url] = {"code": 22}
        before = self.state_path.read_bytes()
        before_mtime = self.state_path.stat().st_mtime_ns
        self.run_detection(override_urls)
        self.assert_success(changed=False)
        self.assertEqual(self.state_path.read_bytes(), before)
        self.assertEqual(self.state_path.stat().st_mtime_ns, before_mtime)
        self.assertIn("Using fallback package", self.result.stderr)
        for arch in ARCHES:
            self.assertNotIn(DEFAULT_WECHAT_URLS[arch], self.requests)

    def test_invalid_deb_and_previous_failure_fall_back_to_default(self):
        invalid = self.directory / "invalid.deb"
        invalid.write_text("<html>download unavailable</html>")
        override_urls = {}
        for arch in ARCHES:
            override_url = f"https://packages.example.invalid/invalid-{arch}.deb"
            override_urls[f"WECHAT_{arch.upper()}_URL"] = override_url
            self.rules[override_url] = {"path": str(invalid)}
            self.rules[self.state[f"WECHAT_{arch.upper()}_URL"]] = {"code": 22}
            self.rules[DEFAULT_WECHAT_URLS[arch]] = {"path": str(self.packages["4.1.13.29", "latest", arch])}
        self.run_detection(override_urls)
        self.assert_success(changed=True)
        self.assertIn("Invalid Debian package", self.result.stderr)
        self.assertIn("Using fallback package", self.result.stderr)
        for arch in ARCHES:
            self.assert_wechat_package(arch, DEFAULT_WECHAT_URLS[arch], "4.1.13.29", "latest")

    def test_all_urls_failing_exits_nonzero_and_preserves_existing_state(self):
        self.rules[self.state["WECHAT_ARM64_URL"]] = {"code": 22}
        self.rules[DEFAULT_WECHAT_URLS["arm64"]] = {"code": 22}
        # Even if AMD64 has a newer package available, ARM64 failure must not write partial state.
        self.rules[self.state["WECHAT_AMD64_URL"]] = {"path": str(self.packages["4.1.13.29", "latest", "amd64"])}
        before = self.state_path.read_bytes()
        before_mtime = self.state_path.stat().st_mtime_ns
        self.run_detection()
        self.assertNotEqual(self.result.returncode, 0)
        self.assertEqual(self.state_path.read_bytes(), before)
        self.assertEqual(self.state_path.stat().st_mtime_ns, before_mtime)
        self.assertEqual(self.output_path.read_text(), "")
        self.assertEqual(self.summary_path.read_text(), "")
        self.assertIn("Failed to download a valid package from all configured URLs", self.result.stderr)

    def test_missing_state_file_bootstrap_and_failure_leaves_no_partial_state(self):
        self.state_path.unlink()
        self.rules[DEFAULT_WECHAT_URLS["amd64"]] = {"path": str(self.packages["4.1.13.29", "latest", "amd64"])}
        self.rules[DEFAULT_WECHAT_URLS["arm64"]] = {"code": 22}
        self.run_detection()
        self.assertNotEqual(self.result.returncode, 0)
        self.assertFalse(self.state_path.exists())
        self.assertEqual(self.output_path.read_text(), "")
        self.assertEqual(self.summary_path.read_text(), "")
        self.assertEqual(list(self.directory.glob(".upstream.env.*")), [])

        self.rules[DEFAULT_WECHAT_URLS["arm64"]] = {"path": str(self.packages["4.1.13.29", "latest", "arm64"])}
        self.run_detection()
        self.assert_success(changed=True)
        for arch in ARCHES:
            self.assert_wechat_package(arch, DEFAULT_WECHAT_URLS[arch], "4.1.13.29", "latest")
            self.assertEqual(self.requests.count(DEFAULT_WECHAT_URLS[arch]), 1)
        self.assertTrue(self.read_state()["WECHAT_LAST_CHECKED_AT"])


if __name__ == "__main__":
    unittest.main()
