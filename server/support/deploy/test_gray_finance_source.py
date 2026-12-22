"""Offline source/reader gate. GRAY_FINANCE_BASELINE_REPO may be a shallow public checkout."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

import gray_finance_source as source


ROOT = Path(__file__).resolve().parents[3]
BASE = Path(os.environ.get("GRAY_FINANCE_BASELINE_REPO", ROOT))
STEP = "Verify public baseline and isolated gray finance reader"
PUBLIC_REPO = "Mandked4bz/ztapi-source"

# Test-only overlay: neither exported source tree nor release executable contains this probe.
GLM = r'''package finance
import ("errors"; "testing")
func TestGrayReaderFrozenGLM(t *testing.T) {
    for _, routes := range []string{"[8]", "[2,8]"} {
        s := Settlement{PriceSnapshotJSON: `{"SourceModel":"glm-5.3","PricePolicy":"xcloud_glm53_20261030","PriceSourceID":1844,"PriceSourceVersion":5,"AllowedChannelIDs":` + routes + `}`}
        q, err := estimateFrozenXcloudUsage(s, 8, "https://www.xcloudtoken.com", []UsageDimension{
            {Dimension:"input_tokens", Quantity:3000}, {Dimension:"output_tokens", Quantity:1000}, {Dimension:"cache_read", Quantity:500},
        }, nil)
        if routes == "[8]" && (err != nil || !q.IsEstimate || q.CostUSDT != "0.0159") { t.Fatal("old supported route changed") }
        if routes == "[2,8]" && (!errors.Is(err, ErrXcloudQuoteMissing) || q.IsEstimate) { t.Fatal("unauthorized route acquired an estimate") }
    }
}
'''


def files(root):
    return {p.relative_to(root).as_posix(): hashlib.sha256(p.read_bytes()).hexdigest()
            for p in (root / "server").rglob("*") if p.is_file()}


def check_go(case, root, expected, tmp):
    env = {k: v for k, v in os.environ.items() if "LIVE" not in k.upper() and
           not k.upper().startswith(("ZTAPI_", "TELEGRAM_")) and "DSN" not in k.upper()}
    env.update(GOWORK="off", GOFLAGS="-mod=readonly", GOENV="off", GOTOOLCHAIN="local",
               GOPROXY="off", GOSUMDB="off", GOTELEMETRY="off", CGO_ENABLED="0")
    module = root / "server"
    probe = tmp / "probe.go"
    probe.write_text(GLM, encoding="ascii")
    overlay = tmp / "overlay.json"
    overlay.write_text(json.dumps({"Replace": {str(module / "finance" / "gray_glm_test.go"): str(probe)}}),
                       encoding="ascii")
    # Match package AND top-level test; go test succeeds even when -run matches nothing.
    names = {n for ns in expected.values() for n in ns}
    run = subprocess.run(["go", "test", "-p", "2", "-count=1", "-timeout=4m", "-json",
                          "-overlay", str(overlay), "-run", "^(" + "|".join(sorted(names)) + ")$",
                          *("./" + p for p in expected)], cwd=module, env=env,
                         stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=600)
    seen = set()
    for line in run.stdout.splitlines():
        event = json.loads(line)
        if event.get("Action") == "pass" and event.get("Test") in names:
            seen.add((event["Package"], event["Test"]))
    want = {("github.com/QuantumNous/new-api/" + p, n) for p, ns in expected.items() for n in ns}
    case.assertEqual(want - seen, set(), "missing passing reader probes")
    case.assertEqual(run.returncode, 0, "isolated Go gate failed")


def verify_run(run, repo, sha):
    """Check saved gh run view --json workflowName,url,headSha,status,conclusion,jobs evidence."""
    def passed(row):
        return row.get("status", "").lower() == "completed" and row.get("conclusion", "").lower() == "success"

    if not (re.fullmatch(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", repo) and re.fullmatch(r"[a-f0-9]{40}", sha)
            and re.fullmatch(r"https://github\.com/" + re.escape(repo) + r"/actions/runs/[1-9][0-9]*", run["url"])
            and run["workflowName"] == "ZTAPI financial integrity" and run["headSha"] == sha and passed(run)):
        raise ValueError("wrong or unsuccessful financial workflow")
    jobs = run["jobs"]
    required = {"media-commercial-gates", "commercial-finance", "financial-integrity",
                "usdt-settled-replay", "health-integrity"}
    for name in required:
        match = [j for j in jobs if j["name"] == name]
        if len(match) != 1 or not passed(match[0]):
            raise ValueError("mandatory job missing or unsuccessful: " + name)
        if name == "commercial-finance":
            steps = [s for s in match[0]["steps"] if s["name"] == STEP]
            if len(steps) != 1 or not passed(steps[0]):
                raise ValueError("gray finance reader step did not succeed")


def verify_pair(args):
    parser = argparse.ArgumentParser(description="Verify two trusted, operator-exported GitHub run detail JSONs")
    parser.add_argument("--private", nargs=3, required=True, metavar=("REPO", "SHA", "JSON"))
    parser.add_argument("--public", nargs=2, required=True, metavar=("SHA", "JSON"))
    opts = parser.parse_args(args)
    if opts.private[0].casefold() == PUBLIC_REPO.casefold():
        parser.error("two distinct repositories required")
    for repo, sha, path in (opts.private, [PUBLIC_REPO, *opts.public]):
        try:
            verify_run(json.loads(Path(path).read_text(encoding="utf-8-sig")), repo, sha)
        except (KeyError, ValueError, TypeError, AttributeError, OSError):
            sys.exit("missing, mismatched or unsuccessful CI evidence")
    print("verified: both final SHAs, five jobs and both gray finance steps succeeded")


class FinanceSourceTest(unittest.TestCase):
    def test_receipt_rejects_green_workflow_with_skipped_or_absent_step(self):
        ok = {"status": "completed", "conclusion": "success"}
        step = {**ok, "name": STEP}
        sha = "a" * 40
        jobs = [{**ok, "name": n, "steps": []} for n in
                ("commercial-finance", "media-commercial-gates", "financial-integrity",
                 "usdt-settled-replay", "health-integrity")]
        run = {**ok, "workflowName": "ZTAPI financial integrity", "headSha": sha, "jobs": jobs,
               "url": "https://github.com/Mandked4bz/ztapi-source/actions/runs/1"}
        for steps in ([], [{**step, "conclusion": "skipped"}], [step, step]):
            jobs[0]["steps"] = steps
            with self.assertRaises(ValueError):
                verify_run(run, PUBLIC_REPO, sha)
        jobs[0]["steps"] = [step]
        verify_run(run, PUBLIC_REPO, sha)
        for repo, revision in ((PUBLIC_REPO, "b" * 40), ("fixture/private", sha)):
            with self.assertRaises(ValueError):
                verify_run(run, repo, revision)

    def test_missing_or_mismatched_inputs_leave_no_output(self):
        with tempfile.TemporaryDirectory() as td:
            tmp = Path(td)
            with self.assertRaises(source.SourceError):
                source.materialize(tmp, ROOT, tmp / "missing")
            self.assertFalse((tmp / "missing").exists())
            with mock.patch.dict(source.OVERLAY, {"server/support/provider.go": "0" * 64}):
                with self.assertRaises(source.SourceError):
                    source.materialize(BASE, ROOT, tmp / "tampered")
            self.assertFalse((tmp / "tampered").exists())
            with self.assertRaises(source.SourceError):
                source.materialize(BASE, ROOT, tmp)

    def test_real_public_baseline_and_support_delta(self):
        common = {"finance": ["TestGrayReaderFrozenGLM", "TestFinanceUsesExactFrozenXcloudQuoteAndActualChannel",
                              "TestSupportUsageQuoteIsAutomaticAndNeverCustomerSettlement"],
                  "cmd/ztapi-finance": ["TestFinanceSiteAndTelegramReadersAreCombinedOnceAndFailClosed",
                                        "TestFinanceSupportStoreCannotWriteMigrateOrCreateMissingFile"]}
        with tempfile.TemporaryDirectory() as td:
            tmp = Path(td)
            old, new = tmp / "baseline", tmp / "reader"
            source.materialize(BASE, None, old, legacy=True)
            proof = source.materialize(BASE, ROOT, new)
            before, after = files(old), files(new)
            self.assertEqual(len(before), 2409)
            changed = {p for p in before.keys() | after.keys() if before.get(p) != after.get(p)}
            self.assertEqual(changed, set(source.OVERLAY))
            self.assertEqual(sorted(changed), proof["changed_paths"])
            self.assertEqual(proof["baseline_remainder_sha256"], proof["candidate_remainder_sha256"])
            self.assertEqual(before["server/finance/xcloud_pricing.go"], after["server/finance/xcloud_pricing.go"])
            check_go(self, old, common, tmp)
            check_go(self, new, {**common, "finance": common["finance"] + [
                "TestSupportDedicatedHaikuRejectsConflictingQuote", "TestSupportDedicatedHaikuNotIncludedByChannelAlone"],
                "support": ["TestGrayHaikuLegacyReaderByCallID"]}, tmp)


if __name__ == "__main__":
    if sys.argv[1:2] == ["verify-runs"]:
        verify_pair(sys.argv[2:])
    else:
        unittest.main()
