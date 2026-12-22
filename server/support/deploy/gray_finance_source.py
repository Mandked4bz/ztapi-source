"""Export the old public finance source plus only the audited gray reader delta.

python3 gray_finance_source.py --baseline-repo PUBLIC_CHECKOUT --output NEW_DIR
Build ./cmd/ztapi-finance from NEW_DIR/server, not from the candidate checkout.
--legacy exports the unmodified baseline without needing a candidate repository.
source.json describes the inputs, not a build, image, deployment or CI approval.
"""
import argparse
import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile


PUBLIC = "a2a340f2802c62376d89d73c5e20427e87e43091"
LEGACY = "37b8091993a140209dc272b1e40b95082670d00c"
SERVER_TREE = "6fd8f2fd4638a03641d77e437fb8dffd7259fa38"
MANIFEST = "86e6a6713133898f1180014694a007f3d795e670395b4c78c0e21ba439e504db"
REPOSITORY = "https://github.com/Mandked4bz/ztapi-source"
OVERLAY = {
    "server/finance/support_usage.go": "2445a53a9c5d56de38525edbfde828f2cd2bdbeb186d614bd1c76151e057c064",
    "server/finance/support_usage_test.go": "5184e212753d2b55307e1144f05aae5a734356cdad092293f74a6353b51603d4",
    "server/support/provider.go": "ce2378a1296e5e333c3925faaf2c4c6a5fc288705effb3f6d190992e7159e90e",
    "server/support/provider_types.go": "3a2b34251fff0ea96da240c11f797a4a42843952579d93d491a10e5be58d511e",
    "server/support/provider_haiku.go": "4fcbafbf8dac4c470bd286476db75742033b96670d62a082b8424bf6c60ff4ba",
    "server/support/provider_haiku_test.go": "0880d025b67191d3546fa9b9a46b02866091f28d4e3f759a43d2193cbdf6c09b",
    "server/support/provider_haiku_reader_test.go": "2e10c518cfb239da887eba861bc04feaecd00754529ebef9de7f3fb20e87e37f",
}


class SourceError(ValueError):
    pass


def require(condition, reason):
    if not condition:
        raise SourceError(reason)


def git(repo, *args, stdin=None):
    env = dict(os.environ, GIT_NO_LAZY_FETCH="1", GIT_ALLOW_PROTOCOL="",
               GIT_TERMINAL_PROMPT="0", GIT_NO_REPLACE_OBJECTS="1", GIT_OPTIONAL_LOCKS="0")
    run = subprocess.run(["git", "-C", str(repo), *args], input=stdin, stdout=subprocess.PIPE,
                         stderr=subprocess.DEVNULL, env=env, timeout=90)
    require(run.returncode == 0, "required local Git object unavailable")
    return run.stdout


def digest(data):
    return hashlib.sha256(data).hexdigest()


def encoded(obj):
    return json.dumps(obj, sort_keys=True, separators=(",", ":")).encode("ascii")


def materialize(baseline, candidate, output, *, legacy=False):
    output = Path(output).absolute()
    require(not os.path.lexists(output), "output must be a new directory")
    require(git(baseline, "cat-file", "-t", PUBLIC).strip() == b"commit" and
            git(baseline, "rev-parse", PUBLIC + ":server").decode().strip() == SERVER_TREE,
            "unexpected public commit or server tree")
    raw = git(baseline, "cat-file", "blob", PUBLIC + ":PUBLIC-SOURCE-MANIFEST.json")
    require(digest(raw) == MANIFEST, "public manifest digest mismatch")
    manifest = json.loads(raw)
    require(manifest["schema_version"] == 1 and manifest["release_commit"] == LEGACY and
            manifest["source_tag"] == "production-" + LEGACY and manifest["source_repository"] == REPOSITORY,
            "public manifest release binding mismatch")
    entries = {v["path"]: v for v in manifest["files"] if v["path"].startswith("server/")}
    base = {p: v["sha256"] for p, v in entries.items()}

    replacements = {}
    if not legacy:
        revision = git(candidate, "rev-parse", "--verify", "HEAD^{commit}").decode().strip()
        for p, expected in OVERLAY.items():
            entry = git(candidate, "ls-tree", revision, "--", p)
            require(entry.startswith(b"100644 blob "), "missing or nonregular customer-service input: " + p)
            data = git(candidate, "cat-file", "blob", revision + ":" + p)
            require(digest(data) == expected, "customer-service input digest mismatch: " + p)
            replacements[p] = data

    # Read raw Git blobs: checkout and git archive can apply CRLF/export filters.
    paths = {}
    for row in git(baseline, "ls-tree", "-rz", PUBLIC, "--", "server").split(b"\0")[:-1]:
        info, name = row.split(b"\t", 1)
        mode, kind, oid = info.split()
        p = name.decode("utf-8")
        require(mode == b"100644" and kind == b"blob" and p in base and p not in paths,
                "unexpected baseline entry or mode")
        paths[p] = oid
    require(paths.keys() == base.keys(), "incomplete old server tree")
    blobs = io.BytesIO(git(baseline, "cat-file", "--batch", stdin=b"\n".join(paths.values()) + b"\n"))
    with tempfile.TemporaryDirectory(dir=output.parent) as tmp:
        stage = Path(tmp) / "source"
        stage.mkdir()
        for p, oid in paths.items():
            size = entries[p]["size"]
            require(blobs.readline().split() == [oid, b"blob", str(size).encode()], "baseline blob mismatch")
            data = blobs.read(size)
            require(blobs.read(1) == b"\n" and digest(data) == base[p], "baseline content mismatch")
            dest = stage / p
            dest.parent.mkdir(parents=True, exist_ok=True)
            dest.write_bytes(replacements.get(p, data))
        require(not blobs.read(1), "unexpected trailing baseline data")
        for p in replacements.keys() - paths.keys():
            (stage / p).write_bytes(replacements[p])

        after = {p.relative_to(stage).as_posix(): digest(p.read_bytes())
                 for p in (stage / "server").rglob("*") if p.is_file()}
        changed = sorted(p for p in base.keys() | after.keys() if base.get(p) != after.get(p))
        require(after == {**base, **{p: OVERLAY[p] for p in replacements}} and changed == sorted(replacements),
                "materialized tree mismatch")
        def remainder(tree):
            return digest(encoded({p: h for p, h in tree.items() if p not in OVERLAY}))

        proof = {"public_commit": PUBLIC, "baseline_revision": LEGACY, "baseline_server_tree": SERVER_TREE,
                 "public_manifest_sha256": MANIFEST, "changed_paths": changed, "server_sha256": digest(encoded(after)),
                 "baseline_remainder_sha256": remainder(base), "candidate_remainder_sha256": remainder(after)}
        (stage / "source.json").write_bytes(encoded(proof) + b"\n")
        stage.rename(output)
        return proof


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--baseline-repo", type=Path, required=True)
    parser.add_argument("--candidate-repo", type=Path, default=Path(__file__).resolve().parents[3])
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--legacy", action="store_true")
    args = parser.parse_args()
    try:
        proof = materialize(args.baseline_repo, args.candidate_repo, args.output, legacy=args.legacy)
    except SourceError as exc:
        sys.exit(str(exc))
    print(encoded(proof).decode("ascii"))


if __name__ == "__main__":
    main()
