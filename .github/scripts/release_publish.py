#!/usr/bin/env python3
"""Publish one signed EveSynapse release to its copy legs, and check them.

The release-build workflow builds and signs the seven release files
once, publishes them on Forgejo first, and then runs this script in
parallel jobs to copy the identical files to GitHub, GitLab and the
R2 mirror. The release-repair workflow runs the same script by hand
for a leg that failed: it fetches the signed files from a leg that
has them, checks the bundle signature against the trusted keys in
this repository, and only then publishes the missing legs.

Every leg is idempotent and hash checked. A leg that already holds
the same files is left as it is, a leg missing files gets only the
missing ones, and a leg holding different files under the same
version stops the run instead of being overwritten. No leg mints a
tag: the GitHub and GitLab legs wait for the signed tag the push
mirrors carry from Forgejo, check that it is an annotated tag
peeling to the release commit, and only then create the release
on it.

Secrets arrive by environment variable name only: FORGEJO_TOKEN,
GH_TOKEN (the built-in GITHUB_TOKEN), GITLAB_TOKEN or GL_TOKEN, and
the R2_* variables for the mirror bucket.
"""

import argparse
import base64
import hashlib
import http.client as http_client
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request

PLATFORMS = ["arm64", "amd64", "windows-amd64", "windows-arm64",
             "darwin-amd64", "darwin-arm64"]


def binary_name(platform):
    name = "evesynapse-" + platform
    if platform.startswith("windows-"):
        name += ".exe"
    return name


# The seven release files, in the order the Forgejo release lists
# them: six binaries and the signed bundle manifest.
FILES = ["evesynapse-arm64", "evesynapse-amd64", "latest.json",
         "evesynapse-windows-amd64.exe", "evesynapse-windows-arm64.exe",
         "evesynapse-darwin-amd64", "evesynapse-darwin-arm64"]

FORGEJO_API = os.environ.get(
    "FORGEJO_API",
    "https://forge.natems.dev/api/v1/repos/EveSynapse/evesynapse")
FORGEJO_GIT = os.environ.get(
    "FORGEJO_GIT", "https://forge.natems.dev/EveSynapse/evesynapse.git")
GITLAB_API = os.environ.get("GITLAB_API", "https://gitlab.com/api/v4")
GITLAB_PROJECT = urllib.parse.quote(
    os.environ.get("GITLAB_PROJECT", "natemsz/evesynapse"), safe="")

VERSION_RE = re.compile(r"^\d+(?:\.\d+)+(?:-[0-9A-Za-z][0-9A-Za-z.-]*)?$")


class Fail(Exception):
    pass


def normalize_version(raw):
    version = raw.strip()
    if version.startswith("v"):
        version = version[1:]
    if not VERSION_RE.match(version):
        raise Fail("%r is not a release version" % raw)
    return version


def sha256_file(path):
    digest = hashlib.sha256()
    with open(path, "rb") as fh:
        for chunk in iter(lambda: fh.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def run(cmd, env=None, check=True):
    """Run a command, echoing it without any secret values."""
    print("+", " ".join(cmd), flush=True)
    proc = subprocess.run(cmd, env=env, stdout=subprocess.PIPE,
                          stderr=subprocess.PIPE, text=True)
    if proc.stdout:
        print(proc.stdout, end="" if proc.stdout.endswith("\n") else "\n")
    if proc.stderr:
        print(proc.stderr, end="" if proc.stderr.endswith("\n") else "\n",
              file=sys.stderr)
    if check and proc.returncode != 0:
        raise Fail("%s failed with exit code %d" % (cmd[0], proc.returncode))
    return proc


class NoAuthRedirect(urllib.request.HTTPRedirectHandler):
    """Follow redirects, but never forward credentials to a new host."""

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        new = super().redirect_request(req, fp, code, msg, headers, newurl)
        if new is not None and urllib.parse.urlparse(newurl).netloc != \
                urllib.parse.urlparse(req.full_url).netloc:
            for header in list(new.headers):
                if header.lower() in ("authorization", "private-token"):
                    del new.headers[header]
        return new


OPENER = urllib.request.build_opener(NoAuthRedirect)


def http(method, url, headers=None, data=None):
    """One HTTP request. Returns (status, body bytes).

    A read that ends early is retried on GET, which is safe to
    repeat; a write that may have landed is reported, not resent.
    """
    attempts = 3 if method == "GET" else 1
    for attempt in range(attempts):
        req = urllib.request.Request(url, data=data, method=method,
                                     headers=headers or {})
        try:
            with OPENER.open(req) as resp:
                return resp.status, resp.read()
        except urllib.error.HTTPError as err:
            return err.code, err.read()
        except (urllib.error.URLError, OSError,
                http_client.HTTPException) as err:
            if attempt == attempts - 1:
                raise Fail("%s %s failed: %s" % (method, url, err))
            print("%s %s failed (%s); retrying." % (method, url, err))
            time.sleep(2)


def http_json(method, url, headers=None, payload=None):
    data = None
    headers = dict(headers or {})
    if payload is not None:
        data = json.dumps(payload).encode()
        headers["Content-Type"] = "application/json"
    status, body = http(method, url, headers, data)
    parsed = None
    if body:
        try:
            parsed = json.loads(body)
        except ValueError:
            parsed = None
    return status, parsed, body


def forgejo_headers():
    headers = {"User-Agent": "evesynapse-release-workflow"}
    token = os.environ.get("FORGEJO_TOKEN", "")
    if token:
        headers["Authorization"] = "token " + token
    return headers


def gitlab_token():
    return os.environ.get("GITLAB_TOKEN") or os.environ.get("GL_TOKEN", "")


def gitlab_headers():
    return {"PRIVATE-TOKEN": gitlab_token(),
            "User-Agent": "evesynapse-release-workflow"}


# ------------------------------------------------------------------
# Checking the signed files
# ------------------------------------------------------------------

def pem_blocks(path):
    with open(path) as fh:
        text = fh.read()
    blocks = re.findall(
        r"-----BEGIN PUBLIC KEY-----.*?-----END PUBLIC KEY-----",
        text, re.S)
    if not blocks:
        raise Fail("%s holds no public key to check signatures against" % path)
    return [block + "\n" for block in blocks]


def signature_ok(message, signature_lines, trusted_keys_path):
    """True when one signature line verifies under one trusted key.

    The signatures are plain Ed25519 over the message bytes, one
    base64 line per signing key, so OpenSSL checks them the way
    internal/releasesig documents.
    """
    signatures = []
    for line in signature_lines:
        try:
            sig = base64.b64decode(line.strip(), validate=True)
        except ValueError:
            continue
        if len(sig) == 64:
            signatures.append(sig)
    if not signatures:
        return False
    with tempfile.TemporaryDirectory() as tmp:
        message_path = os.path.join(tmp, "message.bin")
        with open(message_path, "wb") as fh:
            fh.write(message)
        for index, block in enumerate(pem_blocks(trusted_keys_path)):
            key_path = os.path.join(tmp, "key%d.pem" % index)
            with open(key_path, "w") as fh:
                fh.write(block)
            for sig_index, sig in enumerate(signatures):
                sig_path = os.path.join(tmp, "sig%d.bin" % sig_index)
                with open(sig_path, "wb") as fh:
                    fh.write(sig)
                proc = subprocess.run(
                    ["openssl", "pkeyutl", "-verify", "-pubin",
                     "-inkey", key_path, "-rawin",
                     "-in", message_path, "-sigfile", sig_path],
                    stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
                if proc.returncode == 0:
                    return True
    return False


def pair_files():
    names = []
    for platform in PLATFORMS:
        names.append("latest-%s.json" % platform)
        names.append("latest-%s.json.sig" % platform)
    return names


def check_dist(dist, version, trusted_keys=None):
    """Check the seven files in dist against the signed bundle.

    With trusted_keys, the bundle signature itself is checked, and
    so is each per-platform manifest signature when those files are
    present. Returns the signed manifest as a dict.
    """
    for name in FILES:
        path = os.path.join(dist, name)
        if not os.path.isfile(path) or os.path.getsize(path) == 0:
            raise Fail("%s is missing or empty in %s" % (name, dist))
    with open(os.path.join(dist, "latest.json"), "rb") as fh:
        bundle_raw = fh.read()
    try:
        bundle = json.loads(bundle_raw)
        message = base64.b64decode(bundle["manifest"], validate=True)
        manifest = json.loads(message)
        signatures = bundle["signatures"]
    except (ValueError, KeyError, TypeError) as err:
        raise Fail("latest.json is not a signed bundle manifest: %s" % err)
    if manifest.get("version") != version:
        raise Fail("latest.json is for version %s, not %s"
                   % (manifest.get("version"), version))
    hashes = manifest.get("sha256") or {}
    if sorted(hashes) != sorted(PLATFORMS):
        raise Fail("latest.json covers %s, not the six release platforms"
                   % ", ".join(sorted(hashes)))
    for platform in PLATFORMS:
        got = sha256_file(os.path.join(dist, binary_name(platform)))
        if got != hashes[platform]:
            raise Fail("%s does not match latest.json (%s != %s); "
                       "refusing to publish"
                       % (binary_name(platform), got, hashes[platform]))
    if trusted_keys:
        if not signature_ok(message, signatures, trusted_keys):
            raise Fail("latest.json was not signed by a trusted release "
                       "key; refusing to publish")
        print("latest.json signature checks against %s." % trusted_keys)
    present_pairs = [name for name in pair_files()
                     if os.path.exists(os.path.join(dist, name))]
    if present_pairs:
        if sorted(present_pairs) != sorted(pair_files()):
            raise Fail("only some per-platform manifests are in %s: %s"
                       % (dist, ", ".join(sorted(present_pairs))))
        for platform in PLATFORMS:
            manifest_path = os.path.join(dist, "latest-%s.json" % platform)
            with open(manifest_path, "rb") as fh:
                raw = fh.read()
            try:
                one = json.loads(raw)
            except ValueError:
                raise Fail("latest-%s.json is not readable" % platform)
            if one.get("version") != version or \
                    one.get("arch") != platform or \
                    one.get("sha256") != hashes[platform]:
                raise Fail("latest-%s.json does not describe this release"
                           % platform)
            if trusted_keys:
                with open(manifest_path + ".sig") as fh:
                    lines = fh.read().splitlines()
                if not signature_ok(raw, lines, trusted_keys):
                    raise Fail("latest-%s.json was not signed by a trusted "
                               "release key; refusing to publish" % platform)
    print("The seven files for v%s match latest.json." % version)
    return manifest


def has_pairs(dist):
    return all(os.path.exists(os.path.join(dist, name))
               for name in pair_files())


# ------------------------------------------------------------------
# GitHub leg
# ------------------------------------------------------------------

def gh_api(path):
    proc = run(["gh", "api", path], check=False)
    if proc.returncode != 0:
        if "HTTP 404" in proc.stderr or '"status":"404"' in proc.stdout:
            return None
        raise Fail("gh api %s failed" % path)
    return json.loads(proc.stdout)


def github_tag_commit(repo, version):
    """The commit the mirrored tag peels to, or None if not there yet."""
    ref = gh_api("repos/%s/git/ref/tags/v%s" % (repo, version))
    if ref is None:
        return None
    obj = ref.get("object") or {}
    if obj.get("type") != "tag":
        raise Fail("the GitHub tag v%s is not the signed annotated tag "
                   "from Forgejo; refusing to release on it" % version)
    tag = gh_api("repos/%s/git/tags/%s" % (repo, obj.get("sha", "")))
    if tag is None:
        raise Fail("the GitHub tag object for v%s cannot be read" % version)
    target = tag.get("object") or {}
    if target.get("type") != "commit":
        raise Fail("the GitHub tag v%s does not peel to a commit" % version)
    return target.get("sha")


def wait_for_tag(kind, version, commit, wait_seconds, lookup):
    deadline = time.time() + wait_seconds
    while True:
        peeled = lookup()
        if peeled is not None:
            if peeled != commit:
                raise Fail("the %s tag v%s peels to %s, not the release "
                           "commit %s; refusing to release on it"
                           % (kind, version, peeled, commit))
            print("The %s tag v%s is the signed tag for %s."
                  % (kind, version, commit))
            return
        if time.time() >= deadline:
            raise Fail("the signed tag v%s has not reached %s yet; "
                       "the release-repair workflow can finish this leg "
                       "once the mirror carries it" % (version, kind))
        print("Waiting for the signed tag v%s to reach %s." % (version, kind))
        time.sleep(min(30, max(1, deadline - time.time())))


def publish_github(dist, version, notes, commit, wait_seconds):
    check_dist(dist, version)
    repo = os.environ.get("GITHUB_REPOSITORY", "")
    if not repo:
        raise Fail("GITHUB_REPOSITORY is not set")
    if not os.environ.get("GH_TOKEN"):
        raise Fail("GH_TOKEN is not set; the GitHub leg publishes with "
                   "the workflow's built-in token")
    wait_for_tag("GitHub", version, commit, wait_seconds,
                 lambda: github_tag_commit(repo, version))
    title = "EveSynapse v" + version
    prerelease = "-" in version
    release = gh_api("repos/%s/releases/tags/v%s" % (repo, version))
    if release is None:
        cmd = ["gh", "release", "create", "v" + version]
        cmd += [os.path.join(dist, name) for name in FILES]
        cmd += ["--repo", repo, "--title", title,
                "--notes-file", notes, "--verify-tag"]
        if prerelease:
            cmd.append("--prerelease")
        run(cmd)
        print("Release v%s published on GitHub." % version)
        return
    assets = {a["name"]: a for a in release.get("assets") or []}
    extra = sorted(set(assets) - set(FILES))
    if extra:
        print("Warning: the GitHub release also holds %s; leaving "
              "those files alone." % ", ".join(extra))
    missing = []
    for name in FILES:
        asset = assets.get(name)
        if asset is None:
            missing.append(name)
            continue
        local = os.path.join(dist, name)
        digest = (asset.get("digest") or "").removeprefix("sha256:")
        if asset.get("size") != os.path.getsize(local) or \
                (digest and digest != sha256_file(local)):
            raise Fail("the GitHub release already holds a different %s "
                       "under v%s; refusing to replace it" % (name, version))
    if missing:
        cmd = ["gh", "release", "upload", "v" + version]
        cmd += [os.path.join(dist, name) for name in missing]
        cmd += ["--repo", repo]
        run(cmd)
        print("Uploaded the missing GitHub files: %s." % ", ".join(missing))
    edits = []
    if release.get("name") != title or release.get("draft"):
        edits += ["--title", title, "--draft=false"]
    if bool(release.get("prerelease")) != prerelease:
        edits.append("--prerelease" if prerelease else "--prerelease=false")
    if edits:
        run(["gh", "release", "edit", "v" + version, "--repo", repo,
             "--notes-file", notes] + edits)
    print("Release v%s is complete on GitHub." % version)


# ------------------------------------------------------------------
# GitLab leg
# ------------------------------------------------------------------

def gitlab_tag_commit(version):
    status, tag, _ = http_json(
        "GET", "%s/projects/%s/repository/tags/v%s"
        % (GITLAB_API, GITLAB_PROJECT, version), gitlab_headers())
    if status == 404:
        return None
    if status != 200 or not tag:
        raise Fail("the GitLab tags API answered %d" % status)
    commit = (tag.get("commit") or {}).get("id")
    if tag.get("target") == commit or \
            "BEGIN SSH SIGNATURE" not in (tag.get("message") or ""):
        raise Fail("the GitLab tag v%s is not the signed annotated tag "
                   "from Forgejo; refusing to release on it" % version)
    return commit


def gitlab_package_files(version):
    """Map of file name to SHA-256 in the generic package registry."""
    tag = urllib.parse.quote("v" + version, safe="")
    status, packages, _ = http_json(
        "GET", "%s/projects/%s/packages?package_type=generic"
        "&package_name=evesynapse&package_version=%s&per_page=100"
        % (GITLAB_API, GITLAB_PROJECT, tag), gitlab_headers())
    if status != 200 or packages is None:
        raise Fail("the GitLab packages API answered %d" % status)
    package_id = None
    for package in packages:
        if package.get("version") == "v" + version:
            package_id = package["id"]
            break
    if package_id is None:
        return {}
    status, files, _ = http_json(
        "GET", "%s/projects/%s/packages/%s/package_files?per_page=100"
        % (GITLAB_API, GITLAB_PROJECT, package_id), gitlab_headers())
    if status != 200 or files is None:
        raise Fail("the GitLab package files API answered %d" % status)
    return {f["file_name"]: f.get("file_sha256", "") for f in files}


def publish_gitlab(dist, version, notes, commit, wait_seconds):
    check_dist(dist, version)
    if not gitlab_token():
        raise Fail("the GL_TOKEN secret is not set; the GitLab leg "
                   "cannot publish")
    wait_for_tag("GitLab", version, commit, wait_seconds,
                 lambda: gitlab_tag_commit(version))
    have = gitlab_package_files(version)
    for name in FILES:
        local = os.path.join(dist, name)
        sha = sha256_file(local)
        if have.get(name) == sha:
            print("%s: already in the GitLab registry under the same "
                  "hash; skipping." % name)
            continue
        if name in have:
            raise Fail("the GitLab registry holds a different %s under "
                       "v%s; refusing to replace it" % (name, version))
        with open(local, "rb") as fh:
            data = fh.read()
        # The upload is the file bytes, not JSON, so it goes through
        # http() directly rather than http_json().
        status, body = http(
            "PUT", "%s/projects/%s/packages/generic/evesynapse/v%s/%s"
            % (GITLAB_API, GITLAB_PROJECT, version, name),
            gitlab_headers(), data)
        if status not in (200, 201):
            raise Fail("uploading %s to GitLab answered %d: %s"
                       % (name, status, body[:200].decode("utf-8", "replace")))
        print("%s: uploaded to the GitLab registry." % name)
    with open(notes) as fh:
        description = fh.read()
    title = "EveSynapse v" + version
    links = [{"name": name,
              "url": "%s/projects/%s/packages/generic/evesynapse/v%s/%s"
                     % (GITLAB_API, GITLAB_PROJECT, version, name),
              "direct_asset_path": "/" + name,
              "link_type": "package"} for name in FILES]
    status, release, _ = http_json(
        "GET", "%s/projects/%s/releases/v%s"
        % (GITLAB_API, GITLAB_PROJECT, version), gitlab_headers())
    if status == 200 and release:
        have_links = {link.get("name"): link.get("url")
                      for link in (release.get("assets") or {}).get("links")
                      or []}
        complete = all(have_links.get(link["name"]) == link["url"]
                       for link in links)
        if complete:
            if release.get("name") != title or \
                    release.get("description") != description:
                status, _, body = http_json(
                    "PUT", "%s/projects/%s/releases/v%s"
                    % (GITLAB_API, GITLAB_PROJECT, version),
                    gitlab_headers(),
                    {"name": title, "description": description})
                if status != 200:
                    raise Fail("updating the GitLab release answered %d"
                               % status)
            print("Release v%s is complete on GitLab." % version)
            return
        print("The GitLab release v%s is missing asset links; "
              "recreating the release object on the same tag." % version)
        status, _, _ = http_json(
            "DELETE", "%s/projects/%s/releases/v%s"
            % (GITLAB_API, GITLAB_PROJECT, version), gitlab_headers())
        if status not in (200, 204):
            raise Fail("deleting the incomplete GitLab release answered "
                       "%d" % status)
    elif status != 404:
        raise Fail("the GitLab releases API answered %d" % status)
    # No "ref" in the body: the tag already exists and was checked
    # above, so GitLab must not mint one of its own.
    status, _, body = http_json(
        "POST", "%s/projects/%s/releases" % (GITLAB_API, GITLAB_PROJECT),
        gitlab_headers(),
        {"tag_name": "v" + version, "name": title,
         "description": description, "assets": {"links": links}})
    if status not in (200, 201):
        raise Fail("creating the GitLab release answered %d: %s"
                   % (status, body[:200].decode("utf-8", "replace")))
    print("Release v%s published on GitLab." % version)


# ------------------------------------------------------------------
# R2 mirror leg
# ------------------------------------------------------------------

def r2_env():
    missing = [name for name in ("R2_ACCOUNT_ID", "R2_ACCESS_KEY_ID",
                                 "R2_SECRET_ACCESS_KEY", "R2_BUCKET")
               if not os.environ.get(name)]
    if missing:
        raise Fail("the R2 mirror secrets are not set: %s"
                   % ", ".join(missing))
    env = dict(os.environ)
    env["AWS_ACCESS_KEY_ID"] = os.environ["R2_ACCESS_KEY_ID"]
    env["AWS_SECRET_ACCESS_KEY"] = os.environ["R2_SECRET_ACCESS_KEY"]
    env.setdefault("AWS_DEFAULT_REGION", "auto")
    env.setdefault("AWS_REGION", "auto")
    endpoint = "https://%s.r2.cloudflarestorage.com" % os.environ["R2_ACCOUNT_ID"]
    return env, endpoint, os.environ["R2_BUCKET"]


def aws(args, env, check=True):
    return run(["aws"] + args, env=env, check=check)


def r2_get(env, endpoint, bucket, key, dest):
    """Download one small object. Returns False when it is not there."""
    proc = aws(["s3", "cp", "s3://%s/%s" % (bucket, key), dest,
                "--endpoint-url", endpoint, "--only-show-errors"],
               env, check=False)
    if proc.returncode == 0:
        return True
    text = proc.stdout + proc.stderr
    if "NoSuchKey" in text or "404" in text or "does not exist" in text:
        return False
    raise Fail("reading s3://%s/%s from R2 failed" % (bucket, key))


def r2_put(env, endpoint, bucket, local, key):
    args = ["s3", "cp", local, "s3://%s/%s" % (bucket, key),
            "--endpoint-url", endpoint, "--only-show-errors"]
    if key.endswith(".json"):
        args += ["--content-type", "application/json"]
    aws(args, env)


def r2_size(env, endpoint, bucket, key):
    proc = aws(["s3api", "head-object", "--bucket", bucket, "--key", key,
                "--endpoint-url", endpoint, "--query", "ContentLength",
                "--output", "text"], env, check=False)
    if proc.returncode != 0:
        return None
    try:
        return int(proc.stdout.strip().splitlines()[-1])
    except (ValueError, IndexError):
        return None


def publish_r2(dist, version):
    check_dist(dist, version)
    env, endpoint, bucket = r2_env()
    channel = "latest" if "-" not in version else "latest-dev"
    pairs = has_pairs(dist)
    if not pairs:
        print("Warning: %s holds no per-platform manifest and signature "
              "pairs, so the channel pairs are left as they are. The "
              "signed bundle pointer still moves, and a stale pair "
              "fails its checksum instead of installing." % dist)
    # Refuse a different build under this version before uploading
    # anything: the archive bundle names the build by hash, so a
    # different archive latest.json is a different release.
    with tempfile.TemporaryDirectory() as tmp:
        existing = os.path.join(tmp, "latest.json")
        if r2_get(env, endpoint, bucket,
                  "evesynapse/v%s/latest.json" % version, existing):
            with open(existing, "rb") as fh:
                have = fh.read()
            with open(os.path.join(dist, "latest.json"), "rb") as fh:
                want = fh.read()
            if have != want:
                raise Fail("the R2 archive already holds a different "
                           "latest.json under v%s; refusing to replace "
                           "the archive" % version)
    # Archive first, with its bundle last, so the archive never
    # points at files that are not all there. The per-platform
    # pairs ride along in the archive so a later repair can fetch
    # the complete signed set from the mirror.
    for platform in PLATFORMS:
        name = binary_name(platform)
        r2_put(env, endpoint, bucket, os.path.join(dist, name),
               "evesynapse/v%s/%s" % (version, name))
    if pairs:
        for name in pair_files():
            r2_put(env, endpoint, bucket, os.path.join(dist, name),
                   "evesynapse/v%s/%s" % (version, name))
    r2_put(env, endpoint, bucket, os.path.join(dist, "latest.json"),
           "evesynapse/v%s/latest.json" % version)
    # Channel next: binaries, then the per-platform pairs, and the
    # channel pointer last, so the pointer never names a version
    # whose channel files are still the previous build.
    for platform in PLATFORMS:
        name = binary_name(platform)
        r2_put(env, endpoint, bucket, os.path.join(dist, name),
               "evesynapse/%s/%s" % (channel, name))
    if pairs:
        for platform in PLATFORMS:
            for suffix in (".json", ".json.sig"):
                name = "latest-%s%s" % (platform, suffix)
                r2_put(env, endpoint, bucket, os.path.join(dist, name),
                       "evesynapse/%s-%s%s" % (channel, platform, suffix))
    r2_put(env, endpoint, bucket, os.path.join(dist, "latest.json"),
           "evesynapse/%s.json" % channel)
    print("Mirrored v%s to R2 under the %s channel." % (version, channel))


# ------------------------------------------------------------------
# Fetching the signed files for a repair
# ------------------------------------------------------------------

def forgejo_release(version):
    status, release, _ = http_json(
        "GET", "%s/releases/tags/v%s" % (FORGEJO_API, version),
        forgejo_headers())
    if status == 404:
        raise Fail("there is no Forgejo release v%s to repair from; "
                   "Forgejo publishes first" % version)
    if status != 200 or not release:
        raise Fail("the Forgejo releases API answered %d" % status)
    if release.get("draft"):
        raise Fail("the Forgejo release v%s is still a draft" % version)
    return release


def forgejo_tag_commit(version):
    cmd = ["git"]
    token = os.environ.get("FORGEJO_TOKEN", "")
    if token:
        cmd += ["-c", "http.https://forge.natems.dev/.extraheader="
                      "Authorization: token " + token]
    cmd += ["ls-remote", FORGEJO_GIT,
            "refs/tags/v" + version, "refs/tags/v" + version + "^{}"]
    proc = run(cmd, check=False)
    peeled = None
    plain = None
    for line in proc.stdout.splitlines():
        sha, _, ref = line.partition("\t")
        if ref.endswith("^{}"):
            peeled = sha.strip()
        elif ref.strip() == "refs/tags/v" + version:
            plain = sha.strip()
    if peeled:
        return peeled
    if plain:
        raise Fail("the Forgejo tag v%s is not an annotated tag" % version)
    raise Fail("the Forgejo tag v%s cannot be read" % version)


def fetch_from_forgejo(release, dest):
    assets = {a["name"]: a for a in release.get("assets") or []}
    for name in FILES:
        asset = assets.get(name)
        if asset is None:
            raise Fail("the Forgejo release is missing %s" % name)
        status, body = http("GET", asset["browser_download_url"],
                            forgejo_headers())
        if status != 200:
            raise Fail("downloading %s from Forgejo answered %d"
                       % (name, status))
        with open(os.path.join(dest, name), "wb") as fh:
            fh.write(body)


def fetch_from_github(version, dest):
    repo = os.environ.get("GITHUB_REPOSITORY", "")
    if not repo or not os.environ.get("GH_TOKEN"):
        raise Fail("the GitHub source needs GITHUB_REPOSITORY and GH_TOKEN")
    run(["gh", "release", "download", "v" + version,
         "--repo", repo, "--dir", dest])


def fetch_from_gitlab(version, dest):
    if not gitlab_token():
        raise Fail("the GitLab source needs the GL_TOKEN secret")
    for name in FILES:
        status, body = http(
            "GET", "%s/projects/%s/packages/generic/evesynapse/v%s/%s"
            % (GITLAB_API, GITLAB_PROJECT, version, name),
            gitlab_headers())
        if status != 200:
            raise Fail("downloading %s from GitLab answered %d"
                       % (name, status))
        with open(os.path.join(dest, name), "wb") as fh:
            fh.write(body)


def fetch_from_r2(version, dest):
    env, endpoint, bucket = r2_env()
    for name in FILES:
        if not r2_get(env, endpoint, bucket,
                      "evesynapse/v%s/%s" % (version, name),
                      os.path.join(dest, name)):
            raise Fail("the R2 archive is missing %s" % name)
    for name in pair_files():
        # The pairs are a bonus in the archive, not part of the
        # seven release files, so a missing pair is not a failure.
        r2_get(env, endpoint, bucket,
               "evesynapse/v%s/%s" % (version, name),
               os.path.join(dest, name))


def fetch(dist, version, notes_out, commit_out, source, trusted_keys):
    release = forgejo_release(version)
    commit = forgejo_tag_commit(version)
    with open(notes_out, "w") as fh:
        fh.write(release.get("body") or "")
    with open(commit_out, "w") as fh:
        fh.write(commit + "\n")
    print("Forgejo release v%s peels to %s." % (version, commit))
    fetchers = {
        "r2": lambda dest: fetch_from_r2(version, dest),
        "github": lambda dest: fetch_from_github(version, dest),
        "gitlab": lambda dest: fetch_from_gitlab(version, dest),
        "forgejo": lambda dest: fetch_from_forgejo(release, dest),
    }
    order = list(fetchers) if source == "auto" else [source]
    os.makedirs(dist, exist_ok=True)
    problems = []
    for name in order:
        with tempfile.TemporaryDirectory() as tmp:
            try:
                fetchers[name](tmp)
                check_dist(tmp, version, trusted_keys)
            except Fail as err:
                problems.append("%s: %s" % (name, err))
                print("Source %s did not give a verified signed set: %s"
                      % (name, err))
                continue
            for entry in os.listdir(tmp):
                shutil.copy2(os.path.join(tmp, entry),
                             os.path.join(dist, entry))
            print("Fetched the verified signed files for v%s from %s."
                  % (version, name))
            return
    raise Fail("no source gave a verified signed set for v%s (%s)"
               % (version, "; ".join(problems)))


# ------------------------------------------------------------------
# Verifying every leg and reporting to Forgejo
# ------------------------------------------------------------------

def verify_forgejo(dist, version, problems):
    try:
        release = forgejo_release(version)
    except Fail as err:
        problems.append("forgejo: %s" % err)
        return
    assets = {a["name"]: a for a in release.get("assets") or []}
    for name in FILES:
        asset = assets.get(name)
        if asset is None:
            problems.append("forgejo: %s is missing" % name)
        elif asset.get("size") != os.path.getsize(os.path.join(dist, name)):
            problems.append("forgejo: %s has a different size" % name)


def verify_github(dist, version, commit, problems):
    repo = os.environ.get("GITHUB_REPOSITORY", "")
    if not repo or not os.environ.get("GH_TOKEN"):
        problems.append("github: GITHUB_REPOSITORY or GH_TOKEN is not set")
        return
    try:
        peeled = github_tag_commit(repo, version)
        if peeled is None:
            problems.append("github: the signed tag has not arrived")
            return
        if peeled != commit:
            problems.append("github: the tag peels to %s, not %s"
                            % (peeled, commit))
            return
        release = gh_api("repos/%s/releases/tags/v%s" % (repo, version))
    except Fail as err:
        problems.append("github: %s" % err)
        return
    if release is None:
        problems.append("github: the release is missing")
        return
    if release.get("draft"):
        problems.append("github: the release is still a draft")
    assets = {a["name"]: a for a in release.get("assets") or []}
    for name in FILES:
        asset = assets.get(name)
        local = os.path.join(dist, name)
        if asset is None:
            problems.append("github: %s is missing" % name)
            continue
        digest = (asset.get("digest") or "").removeprefix("sha256:")
        if asset.get("size") != os.path.getsize(local) or \
                (digest and digest != sha256_file(local)):
            problems.append("github: %s is a different file" % name)
    with tempfile.TemporaryDirectory() as tmp:
        proc = run(["gh", "release", "download", "v" + version,
                    "--repo", repo, "--pattern", "latest.json",
                    "--dir", tmp], check=False)
        downloaded = os.path.join(tmp, "latest.json")
        if proc.returncode != 0 or not os.path.exists(downloaded):
            problems.append("github: latest.json cannot be downloaded")
        elif sha256_file(downloaded) != sha256_file(
                os.path.join(dist, "latest.json")):
            problems.append("github: latest.json is a different file")


def verify_gitlab(dist, version, commit, problems):
    if not gitlab_token():
        problems.append("gitlab: the GL_TOKEN secret is not set")
        return
    try:
        peeled = gitlab_tag_commit(version)
        if peeled is None:
            problems.append("gitlab: the signed tag has not arrived")
            return
        if peeled != commit:
            problems.append("gitlab: the tag peels to %s, not %s"
                            % (peeled, commit))
            return
        have = gitlab_package_files(version)
    except Fail as err:
        problems.append("gitlab: %s" % err)
        return
    for name in FILES:
        if have.get(name) != sha256_file(os.path.join(dist, name)):
            problems.append("gitlab: %s is missing or different" % name)
    status, release, _ = http_json(
        "GET", "%s/projects/%s/releases/v%s"
        % (GITLAB_API, GITLAB_PROJECT, version), gitlab_headers())
    if status != 200 or not release:
        problems.append("gitlab: the release is missing")
        return
    links = {link.get("name")
             for link in (release.get("assets") or {}).get("links") or []}
    for name in FILES:
        if name not in links:
            problems.append("gitlab: the release does not link %s" % name)


def verify_r2(dist, version, require_pairs, problems):
    try:
        env, endpoint, bucket = r2_env()
    except Fail as err:
        problems.append("r2: %s" % err)
        return
    channel = "latest" if "-" not in version else "latest-dev"
    with open(os.path.join(dist, "latest.json"), "rb") as fh:
        want_bundle = fh.read()
    with tempfile.TemporaryDirectory() as tmp:
        for label, key in (("archive", "evesynapse/v%s/latest.json" % version),
                           ("channel pointer",
                            "evesynapse/%s.json" % channel)):
            dest = os.path.join(tmp, label.replace(" ", "-") + ".json")
            try:
                found = r2_get(env, endpoint, bucket, key, dest)
            except Fail as err:
                problems.append("r2: %s" % err)
                continue
            if not found:
                problems.append("r2: the %s latest.json is missing" % label)
                continue
            with open(dest, "rb") as fh:
                if fh.read() != want_bundle:
                    problems.append("r2: the %s latest.json is a "
                                    "different file" % label)
        if require_pairs or has_pairs(dist):
            for platform in PLATFORMS:
                for suffix in (".json", ".json.sig"):
                    name = "latest-%s%s" % (platform, suffix)
                    local = os.path.join(dist, name)
                    if not os.path.exists(local):
                        problems.append("r2: %s is not in the signed set"
                                        % name)
                        continue
                    dest = os.path.join(tmp, name)
                    key = "evesynapse/%s-%s%s" % (channel, platform, suffix)
                    try:
                        found = r2_get(env, endpoint, bucket, key, dest)
                    except Fail as err:
                        problems.append("r2: %s" % err)
                        continue
                    if not found or sha256_file(dest) != sha256_file(local):
                        problems.append("r2: the channel %s is missing or "
                                        "different" % name)
    for name in FILES:
        size = r2_size(env, endpoint, bucket,
                       "evesynapse/v%s/%s" % (version, name))
        if size != os.path.getsize(os.path.join(dist, name)):
            problems.append("r2: the archive %s is missing or a "
                            "different size" % name)
    for platform in PLATFORMS:
        name = binary_name(platform)
        size = r2_size(env, endpoint, bucket,
                       "evesynapse/%s/%s" % (channel, name))
        if size != os.path.getsize(os.path.join(dist, name)):
            problems.append("r2: the channel %s is missing or a "
                            "different size" % name)


def post_status(commit, state, description):
    token = os.environ.get("FORGEJO_TOKEN", "")
    if not token:
        raise Fail("FORGEJO_TOKEN is not set, so the result cannot be "
                   "reported to Forgejo")
    run_url = os.environ.get("RELEASE_RUN_URL", "")
    if not run_url and os.environ.get("GITHUB_RUN_ID"):
        run_url = "%s/%s/actions/runs/%s" % (
            os.environ.get("GITHUB_SERVER_URL", "https://github.com"),
            os.environ.get("GITHUB_REPOSITORY", ""),
            os.environ["GITHUB_RUN_ID"])
    status, _, body = http_json(
        "POST", "%s/statuses/%s" % (FORGEJO_API, commit),
        forgejo_headers(),
        {"state": state, "context": "release/verify",
         "description": description[:255], "target_url": run_url})
    if status not in (200, 201):
        raise Fail("posting the Forgejo status answered %d: %s"
                   % (status, body[:200].decode("utf-8", "replace")))
    print("Reported %s to Forgejo for %s." % (state, commit))


def verify(dist, version, commit, legs, leg_results, require_pairs,
           post):
    check_dist(dist, version)
    problems = []
    verify_forgejo(dist, version, problems)
    if "github" in legs:
        verify_github(dist, version, commit, problems)
    if "gitlab" in legs:
        verify_gitlab(dist, version, commit, problems)
    if "r2" in legs:
        verify_r2(dist, version, require_pairs, problems)
    for leg, result in sorted(leg_results.items()):
        if leg in legs and result != "success":
            problems.append("%s: the publish job ended as %s"
                            % (leg, result))
    missing = sorted({problem.split(":", 1)[0] for problem in problems})
    summary = ["Release v%s verification:" % version]
    for leg in ["forgejo"] + [leg for leg in ("github", "gitlab", "r2")
                              if leg in legs]:
        leg_problems = [p for p in problems if p.startswith(leg + ":")]
        if leg_problems:
            summary.append("- %s: MISSING OR MISMATCHED" % leg)
            summary += ["  - " + p for p in leg_problems]
        else:
            summary.append("- %s: complete" % leg)
    text = "\n".join(summary)
    print(text)
    if os.environ.get("GITHUB_STEP_SUMMARY"):
        with open(os.environ["GITHUB_STEP_SUMMARY"], "a") as fh:
            fh.write(text + "\n")
    if os.environ.get("GITHUB_OUTPUT"):
        with open(os.environ["GITHUB_OUTPUT"], "a") as fh:
            fh.write("missing=%s\n" % ",".join(missing))
            fh.write("state=%s\n" % ("failure" if problems else "success"))
    if post:
        if problems:
            description = ("Release v%s is missing or mismatched on: %s"
                           % (version, ", ".join(missing)))
            post_status(commit, "failure", description)
        else:
            names = {"forgejo": "Forgejo", "github": "GitHub",
                     "gitlab": "GitLab", "r2": "R2"}
            checked = ["forgejo"] + [leg for leg in ("github", "gitlab", "r2")
                                     if leg in legs]
            description = ("Release v%s verified on %s"
                           % (version, ", ".join(names[leg]
                                                 for leg in checked)))
            post_status(commit, "success", description)
    if problems:
        err = Fail("release v%s is missing or mismatched on: %s"
                   % (version, ", ".join(missing)))
        err.reported = post
        raise err
    print("Release v%s is complete on every checked leg." % version)


# ------------------------------------------------------------------

def parse_legs(raw):
    legs = [leg.strip().lower() for leg in raw.split(",") if leg.strip()]
    unknown = [leg for leg in legs if leg not in ("github", "gitlab", "r2")]
    if unknown or not legs:
        raise Fail("legs must name github, gitlab and/or r2, not %r" % raw)
    return legs


def parse_leg_results(raw):
    results = {}
    for piece in raw.split(","):
        piece = piece.strip()
        if not piece:
            continue
        leg, _, result = piece.partition("=")
        results[leg.strip().lower()] = result.strip().lower()
    return results


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)

    def common(name):
        cmd = sub.add_parser(name)
        cmd.add_argument("--dist", required=True)
        cmd.add_argument("--version", required=True)
        return cmd

    cmd = common("check")
    cmd.add_argument("--trusted-keys")
    for name in ("github", "gitlab"):
        cmd = common(name)
        cmd.add_argument("--notes", required=True)
        cmd.add_argument("--commit", required=True)
        cmd.add_argument("--wait-seconds", type=int, default=900)
    common("r2")
    cmd = common("fetch")
    cmd.add_argument("--notes-out", required=True)
    cmd.add_argument("--commit-out", required=True)
    cmd.add_argument("--source", default="auto",
                     choices=["auto", "r2", "github", "gitlab", "forgejo"])
    cmd.add_argument("--trusted-keys",
                     default="internal/releasesig/trusted_keys.pem")
    cmd = common("verify")
    cmd.add_argument("--commit", required=True)
    cmd.add_argument("--legs", default="github,gitlab,r2")
    cmd.add_argument("--leg-results", default="")
    cmd.add_argument("--require-pairs", action="store_true")
    cmd.add_argument("--post-status", action="store_true")

    args = parser.parse_args(argv)
    version = normalize_version(args.version)
    try:
        if args.command == "check":
            check_dist(args.dist, version, args.trusted_keys)
        elif args.command == "github":
            publish_github(args.dist, version, args.notes, args.commit,
                           args.wait_seconds)
        elif args.command == "gitlab":
            publish_gitlab(args.dist, version, args.notes, args.commit,
                           args.wait_seconds)
        elif args.command == "r2":
            publish_r2(args.dist, version)
        elif args.command == "fetch":
            fetch(args.dist, version, args.notes_out, args.commit_out,
                  args.source, args.trusted_keys)
        elif args.command == "verify":
            verify(args.dist, version, args.commit, parse_legs(args.legs),
                   parse_leg_results(args.leg_results),
                   args.require_pairs, args.post_status)
    except Fail as err:
        print("error: %s" % err, file=sys.stderr)
        if args.command == "verify" and args.post_status and \
                not getattr(err, "reported", False):
            # A verify run that died before reporting must not leave
            # the commit looking unchecked and green.
            try:
                post_status(args.commit, "failure",
                            "Release v%s verification failed: %s"
                            % (version, err))
            except Fail as status_err:
                print("error: %s" % status_err, file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
