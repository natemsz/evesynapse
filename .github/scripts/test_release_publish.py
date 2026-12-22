#!/usr/bin/env python3
"""Tests for release_publish.py. Run with:

    python3 .github/scripts/test_release_publish.py

The fakes stand in for the aws and gh command line tools and for
the GitLab API, so no test touches a real forge or bucket.
"""

import base64
import hashlib
import json
import os
import subprocess
import sys
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import release_publish as rp

VERSION = "1.2.3.4"
COMMIT = "a" * 40


def sign(key_path, message):
    with tempfile.TemporaryDirectory() as tmp:
        msg = os.path.join(tmp, "msg")
        sig = os.path.join(tmp, "sig")
        with open(msg, "wb") as fh:
            fh.write(message)
        subprocess.run(["openssl", "pkeyutl", "-sign", "-inkey", key_path,
                        "-rawin", "-in", msg, "-out", sig], check=True)
        with open(sig, "rb") as fh:
            return base64.b64encode(fh.read()).decode()


def make_dist(root, version=VERSION):
    """A signed seven-file release set with dummy binaries."""
    dist = os.path.join(root, "dist")
    os.makedirs(dist)
    priv = os.path.join(root, "priv.pem")
    trusted = os.path.join(root, "trusted_keys.pem")
    subprocess.run(["openssl", "genpkey", "-algorithm", "ed25519",
                    "-out", priv], check=True, capture_output=True)
    subprocess.run(["openssl", "pkey", "-in", priv, "-pubout",
                    "-out", trusted], check=True, capture_output=True)
    hashes = {}
    for platform in rp.PLATFORMS:
        data = ("binary for " + platform).encode()
        with open(os.path.join(dist, rp.binary_name(platform)), "wb") as fh:
            fh.write(data)
        hashes[platform] = hashlib.sha256(data).hexdigest()
        manifest = ('{"version":"%s","arch":"%s","sha256":"%s"}\n'
                    % (version, platform, hashes[platform])).encode()
        with open(os.path.join(dist, "latest-%s.json" % platform), "wb") as fh:
            fh.write(manifest)
        with open(os.path.join(dist, "latest-%s.json.sig" % platform),
                  "w") as fh:
            fh.write(sign(priv, manifest) + "\n")
    message = json.dumps({"version": version, "sha256": hashes},
                         separators=(",", ":")).encode()
    bundle = {"manifest": base64.b64encode(message).decode(),
              "signatures": [sign(priv, message)]}
    with open(os.path.join(dist, "latest.json"), "w") as fh:
        fh.write(json.dumps(bundle) + "\n")
    notes = os.path.join(root, "notes.md")
    with open(notes, "w") as fh:
        fh.write("Release notes.\n")
    return dist, trusted, notes


FAKE_AWS = """#!/usr/bin/env python3
import os, shutil, sys
root = os.environ["FAKE_R2_DIR"]
with open(os.environ["FAKE_AWS_LOG"], "a") as fh:
    fh.write(" ".join(sys.argv[1:]) + "\\n")
args = [a for a in sys.argv[1:]
        if a not in ("--only-show-errors", "--content-type",
                     "application/json")]
# Drop the endpoint pair.
clean = []
skip = False
for arg in args:
    if skip:
        skip = False
        continue
    if arg == "--endpoint-url":
        skip = True
        continue
    clean.append(arg)
args = clean
def path(uri):
    assert uri.startswith("s3://"), uri
    return os.path.join(root, uri.split("/", 3)[3])
if args[:2] == ["s3", "cp"]:
    src, dst = args[2], args[3]
    if src.startswith("s3://"):
        if not os.path.exists(path(src)):
            print("An error occurred (NoSuchKey) when calling the "
                  "GetObject operation", file=sys.stderr)
            sys.exit(1)
        shutil.copy2(path(src), dst)
    else:
        os.makedirs(os.path.dirname(path(dst)), exist_ok=True)
        shutil.copy2(src, path(dst))
elif args[:2] == ["s3api", "head-object"]:
    key = args[args.index("--key") + 1]
    target = os.path.join(root, key)
    if not os.path.exists(target):
        print("An error occurred (404) when calling the HeadObject "
              "operation", file=sys.stderr)
        sys.exit(1)
    print(os.path.getsize(target))
else:
    print("unexpected aws call", args, file=sys.stderr)
    sys.exit(2)
"""


class ReleasePublishTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = self.tmp.name
        self.dist, self.trusted, self.notes = make_dist(self.root)
        self.env = mock.patch.dict(os.environ, {
            "GH_TOKEN": "test", "GITHUB_REPOSITORY": "natemsz/evesynapse",
            "GITLAB_TOKEN": "test", "FORGEJO_TOKEN": "test",
        })
        self.env.start()
        self.addCleanup(self.env.stop)

    def fake_aws(self):
        bindir = os.path.join(self.root, "bin")
        os.makedirs(bindir, exist_ok=True)
        with open(os.path.join(bindir, "aws"), "w") as fh:
            fh.write(FAKE_AWS)
        os.chmod(os.path.join(bindir, "aws"), 0o755)
        r2dir = os.path.join(self.root, "r2")
        os.makedirs(r2dir, exist_ok=True)
        log = os.path.join(self.root, "aws.log")
        env = {"PATH": bindir + os.pathsep + os.environ["PATH"],
               "FAKE_R2_DIR": r2dir, "FAKE_AWS_LOG": log,
               "R2_ACCOUNT_ID": "acct", "R2_ACCESS_KEY_ID": "id",
               "R2_SECRET_ACCESS_KEY": "secret", "R2_BUCKET": "bucket"}
        return r2dir, log, env

    def test_check_accepts_signed_set_and_rejects_tampering(self):
        rp.check_dist(self.dist, VERSION, self.trusted)
        with open(os.path.join(self.dist, "evesynapse-arm64"), "ab") as fh:
            fh.write(b"x")
        with self.assertRaises(rp.Fail):
            rp.check_dist(self.dist, VERSION, self.trusted)

    def test_check_rejects_untrusted_signature(self):
        other = os.path.join(self.root, "other")
        os.makedirs(other)
        _, other_trusted, _ = make_dist(other)
        with self.assertRaises(rp.Fail):
            rp.check_dist(self.dist, VERSION, other_trusted)

    def test_r2_order_pointer_last_and_archive_refusal(self):
        r2dir, log, env = self.fake_aws()
        with mock.patch.dict(os.environ, env):
            rp.publish_r2(self.dist, VERSION)
        with open(log) as fh:
            puts = [line.split("s3://bucket/")[1].split(" ")[0]
                    for line in fh if " s3://" in line
                    and line.startswith("s3 cp")]
        archive_bundle = puts.index("evesynapse/v%s/latest.json" % VERSION)
        channel_binaries = [i for i, key in enumerate(puts)
                            if key.startswith("evesynapse/latest/evesynapse-")]
        self.assertTrue(all(i > archive_bundle for i in channel_binaries))
        self.assertEqual(puts[-1], "evesynapse/latest.json")
        self.assertTrue(os.path.exists(
            os.path.join(r2dir, "evesynapse/latest/evesynapse-arm64")))
        # A different build under the same version is refused
        # before anything is uploaded.
        with open(os.path.join(
                r2dir, "evesynapse/v%s/latest.json" % VERSION), "w") as fh:
            fh.write("{}\n")
        with mock.patch.dict(os.environ, env):
            with self.assertRaises(rp.Fail):
                rp.publish_r2(self.dist, VERSION)

    def test_github_creates_on_verified_tag_without_minting(self):
        calls = []

        def fake_api(path):
            if path.endswith("git/ref/tags/v" + VERSION):
                return {"object": {"type": "tag", "sha": "b" * 40}}
            if "/git/tags/" in path:
                return {"object": {"type": "commit", "sha": COMMIT}}
            if "/releases/tags/" in path:
                return None
            raise AssertionError(path)

        with mock.patch.object(rp, "gh_api", fake_api), \
                mock.patch.object(rp, "run",
                                  lambda cmd, **kw: calls.append(cmd)):
            rp.publish_github(self.dist, VERSION, self.notes, COMMIT, 0)
        create = calls[0]
        self.assertEqual(create[:3], ["gh", "release", "create"])
        self.assertIn("--verify-tag", create)
        self.assertNotIn("--target", create)
        for name in rp.FILES:
            self.assertTrue(any(arg.endswith("/" + name) for arg in create))

    def test_github_refuses_lightweight_tag_and_wrong_commit(self):
        def lightweight(path):
            return {"object": {"type": "commit", "sha": COMMIT}}
        with mock.patch.object(rp, "gh_api", lightweight):
            with self.assertRaises(rp.Fail):
                rp.publish_github(self.dist, VERSION, self.notes, COMMIT, 0)

        def wrong_commit(path):
            if "/git/ref/" in path:
                return {"object": {"type": "tag", "sha": "b" * 40}}
            return {"object": {"type": "commit", "sha": "c" * 40}}
        with mock.patch.object(rp, "gh_api", wrong_commit):
            with self.assertRaises(rp.Fail):
                rp.publish_github(self.dist, VERSION, self.notes, COMMIT, 0)

    def test_github_refuses_different_existing_asset(self):
        assets = [{"name": name,
                   "size": os.path.getsize(os.path.join(self.dist, name)),
                   "digest": "sha256:" + "0" * 64} for name in rp.FILES]

        def fake_api(path):
            if "/git/ref/" in path:
                return {"object": {"type": "tag", "sha": "b" * 40}}
            if "/git/tags/" in path:
                return {"object": {"type": "commit", "sha": COMMIT}}
            return {"draft": False, "prerelease": False,
                    "name": "EveSynapse v" + VERSION, "assets": assets}
        with mock.patch.object(rp, "gh_api", fake_api):
            with self.assertRaises(rp.Fail):
                rp.publish_github(self.dist, VERSION, self.notes, COMMIT, 0)

    def test_gitlab_creates_release_without_ref(self):
        state = {"uploads": [], "created": None}

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def reply(self, code, payload):
                body = json.dumps(payload).encode()
                self.send_response(code)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def do_GET(self):
                if "/repository/tags/" in self.path:
                    self.reply(200, {
                        "target": "b" * 40,
                        "message": "EveSynapse\n-----BEGIN SSH SIGNATURE-----",
                        "commit": {"id": COMMIT}})
                elif "/packages?" in self.path:
                    self.reply(200, [])
                elif "/releases/" in self.path:
                    self.reply(404, {"message": "404 Not found"})
                else:
                    self.reply(404, {})

            def do_PUT(self):
                length = int(self.headers.get("Content-Length", 0))
                self.rfile.read(length)
                state["uploads"].append(self.path)
                self.reply(201, {})

            def do_POST(self):
                length = int(self.headers.get("Content-Length", 0))
                state["created"] = json.loads(self.rfile.read(length))
                self.reply(201, {})

        server = HTTPServer(("127.0.0.1", 0), Handler)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(server.shutdown)
        with mock.patch.object(
                rp, "GITLAB_API",
                "http://127.0.0.1:%d/api/v4" % server.server_port):
            rp.publish_gitlab(self.dist, VERSION, self.notes, COMMIT, 0)
        self.assertEqual(len(state["uploads"]), len(rp.FILES))
        created = state["created"]
        self.assertEqual(created["tag_name"], "v" + VERSION)
        self.assertNotIn("ref", created)
        self.assertEqual(
            [link["name"] for link in created["assets"]["links"]], rp.FILES)

    def test_gitlab_package_files_filters_by_version(self):
        queries = []

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def reply(self, code, payload):
                body = json.dumps(payload).encode()
                self.send_response(code)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def do_GET(self):
                if "/packages?" in self.path:
                    queries.append(self.path)
                    if "package_version=v" + VERSION in self.path:
                        self.reply(200, [{"id": 42, "version": "v" + VERSION}])
                    else:
                        self.reply(200, [{"id": 1, "version": "v0.0.0.1"}])
                elif "/packages/42/package_files" in self.path:
                    self.reply(200, [{"file_name": "latest.json",
                                      "file_sha256": "deadbeef"}])
                else:
                    self.reply(404, {})

        server = HTTPServer(("127.0.0.1", 0), Handler)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(server.shutdown)
        with mock.patch.object(
                rp, "GITLAB_API",
                "http://127.0.0.1:%d/api/v4" % server.server_port):
            files = rp.gitlab_package_files(VERSION)
        self.assertEqual(len(queries), 1)
        self.assertIn("package_version=v" + VERSION, queries[0])
        self.assertEqual(files, {"latest.json": "deadbeef"})

    def test_verify_reports_missing_leg_once(self):
        posted = []
        with mock.patch.object(rp, "verify_forgejo", lambda *a: None), \
                mock.patch.object(
                    rp, "verify_github",
                    lambda d, v, c, p: p.append("github: the release is missing")), \
                mock.patch.object(rp, "post_status",
                                  lambda c, s, d: posted.append((s, d))):
            with self.assertRaises(rp.Fail):
                rp.verify(self.dist, VERSION, COMMIT, ["github"], {}, False,
                          True)
        self.assertEqual(len(posted), 1)
        self.assertEqual(posted[0][0], "failure")
        self.assertIn("github", posted[0][1])

    def test_verify_success_posts_success(self):
        posted = []
        with mock.patch.object(rp, "verify_forgejo", lambda *a: None), \
                mock.patch.object(rp, "verify_github", lambda *a: None), \
                mock.patch.object(rp, "post_status",
                                  lambda c, s, d: posted.append((s, d))):
            rp.verify(self.dist, VERSION, COMMIT, ["github"],
                      {"github": "success"}, False, True)
        self.assertEqual(posted[0][0], "success")


if __name__ == "__main__":
    unittest.main()
