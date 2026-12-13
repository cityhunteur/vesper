"""Join the proof catalogue to this run's evidence. Never reuse a past result."""

import argparse
import hashlib
import json
from pathlib import Path
import re
import subprocess
import sys
import tomllib

from callers import replay
from standby import check_dispatch

OUT = Path("target/verification")
CHECKS = (
    "models",
    "sizing",
    "codec",
    "standby",
    "policy",
    "tla",
    "kani",
    "wire",
    "contracts",
    "linux",
    "anneal",
)
ROW = re.compile(r"^\| `(T-[A-Z]+-\d+)` \| \*\*(.+?)\*\*")
PROSE = re.compile(r"^\*\*Theorem `(T-[A-Z]+-\d+)` \((.+?)\)\*\*")


def inventory(registry, specs):
    targets, bounds, checks = (registry[k] for k in ("targets", "bounds", "checks"))
    if targets.keys() & bounds.keys() or set(checks) != set(CHECKS):
        raise ValueError("overlapping classifications or missing/unknown checks")
    for check, scope in checks.items():
        if not scope or not scope.keys() <= targets.keys() or not all(scope.values()):
            raise ValueError(f"invalid evidence mapping for {check}")
    entries = {}
    for spec in specs:
        for number, line in enumerate(spec.read_text().splitlines(), 1):
            match = ROW.match(line) or PROSE.match(line)
            if not match:
                continue
            key, title = match.groups()
            if key in entries:
                raise ValueError(f"duplicate obligation {key}")
            bound = title.startswith(("Known ", "Excluded "))
            source = (bounds if bound else targets).get(key)
            if not source or not Path(source).is_file():
                raise ValueError(
                    f"{key}: missing implementation or wrong classification"
                )
            entries[key] = dict(
                title=title,
                spec=f"{spec}:{number}",
                source=source,
                category="bound" if bound else "target",
                checks={c: checks[c][key] for c in CHECKS if key in checks[c]},
            )
    missing = (targets.keys() | bounds.keys()) - entries.keys()
    if missing:
        raise ValueError(f"undocumented obligations: {sorted(missing)}")
    uncovered = [k for k in targets if not entries[k]["checks"]]
    if uncovered:
        raise ValueError(f"missing evidence mappings: {uncovered}")
    remaining = registry["remaining"]
    if remaining.keys() != targets.keys() or not all(remaining.values()):
        raise ValueError("each target needs an explicit remaining proof obligation")
    needs = set()
    for key, item in registry["system"].items():
        if (
            not item["goal"]
            or not item["needs"]
            or len(set(item["needs"])) != len(item["needs"])
        ):
            raise ValueError(f"invalid composition goal {key}")
        needs.update(item["needs"])
    if needs != entries.keys():
        raise ValueError(f"missing or unknown dependencies: {needs ^ entries.keys()}")
    return entries


def validate_log(check, output):
    markers = {
        "models": (
            "proved (model) T-MEM-1 preserve observed headroom on acquire",
            "T-MEM-5 guest launch settings checked",
            "proved (model) T-MEM-5 shared-cap guest scores",
            "proved (model) T-MEM-5 sufficient base-score margins",
            "proved (model) T-MEM-5 former guest reversal corrected",
            "proved (model) T-MEM-5 global service counterexample",
            "proved (model) T-MEM-4 range, evenness and signed 64-bit arithmetic",
            "proved (model) T-MEM-4 monotonicity in both inputs",
            *(
                f"proved (model) T-DRO-3 {name}\n"
                for name in (
                    "initial",
                    "reserve",
                    "accept error",
                    "admit",
                    "reject",
                    "reject full",
                    "finish rejection",
                    "start stream",
                    "finish stream",
                    "close once",
                    "return slot",
                    "finite reserve",
                )
            ),
        ),
        "standby": (
            "proved (model) T-SHM-1 arm before listen",
            "proved (model) T-SHM-1 preclaim errors cannot serve",
            "proved (model) T-SHM-1 consume before validation",
            "Go standby verified",
            "Go standby mutant rejected",
            "proved (model) T-SHM-1 atomic publication",
            "proved (model) T-SHM-1 warm RUN and EXEC",
            "proved (model) T-SHM-1 old close failure",
            "--- PASS: TestConfigureFinality",
        ),
        "codec": (
            "codec all lengths verified",
            "codec_mutant expected payload postcondition failure",
            "Go codec verified",
            "Go codec mutant rejected",
        ),
        "contracts": (
            "T-UNFS-1 protected IDs and anchor eviction examples passed",
            "T-UNFS-2 patched prot_pair and prot_read examples passed",
            "test all_pinned_routes_are_reachable ... ok",
            "test documented_preboot_only_routes_reject_after_start ... ok",
            "test documented_postboot_only_routes_reject_before_start ... ok",
            "--- PASS: TestAuthorizationBoundary",
            "--- PASS: TestProtocol",
            "--- PASS: TestRoutes",
            "--- PASS: TestVesperShareBindsAllowed",
            "--- PASS: TestVesperNamedVolumes",
            "--- PASS: TestAdmissionPrecedence",
            "--- PASS: TestAllowed",
            "--- PASS: TestSlotConservation",
            "--- PASS: TestOneClientDoesNotTakeEveryConnection",
            "--- PASS: TestRedirectsAndTheStreamShare",
            "--- PASS: TestReadsPassAndTheRestStopsHere",
            "--- PASS: TestRefuseUpstreamProtocolSwitch",
            "--- PASS: TestAQuietStreamEndsAfterItsClientIsGone",
            "--- PASS: TestAStreamEndsWhenItsClientIsGone",
            "--- PASS: TestOwnedFollowsTheGeneration",
            "--- PASS: TestPreservedForAndSweepRemoved",
        ),
        "linux": (
            "ledger cap guard exercised without root",
            "--- PASS: TestWorkerCredentials",
            "--- PASS: TestWorkerRejectsUnprepared",
            "--- PASS: TestWarmClaimBeforeDispatch",
            "--- PASS: TestUnconfiguredWarmControl",
            "--- PASS: TestVerifyPeerIdentity",
            "--- PASS: TestExt4Label",
            "--- PASS: TestCheckVolumesRefusesABadConfig",
            "--- PASS: TestCheckPreservedVolumeRefusesStaleReseed",
        ),
        "kani": (
            "Checking harness all_wire_headers",
            "Checking harness short_payloads",
            "Checking harness binding_addresses",
            "Checking harness peer_addresses",
            "2 successfully verified harnesses, 0 failures, 2 total",
        ),
        "policy": (
            "Go policy verified",
            "Go policy mutant rejected",
            "Go worker verified",
            "Go worker mutant rejected",
            "proved (model) T-AZ-1 envelope exact bound",
            "proved (model) T-AZ-1 default deny",
            "proved (model) T-AZ-1 first matching check cannot be bypassed",
            "proved (model) T-DRO-1 allowed methods",
            "proved (model) T-DRO-1 route segments preserve URL boundaries",
        ),
        "sizing": (
            "Go sizing verified",
            "Go sizing mutant rejected",
            "--- PASS: TestReservedSizingIntervals",
            "--- PASS: TestSizingInputBounds",
        ),
        "wire": (
            "--- PASS: TestRustWire",
            "--- PASS: TestShortWriteAndTruncation",
            "relay round trip and write-half shutdown passed",
            "test result: ok.",
        ),
        "anneal": ("udp.json: selected_unit_verified", "udp-mutant.json: proof_failed"),
        "tla": (
            "Lifecycle passed",
            "Ownership passed",
            "Session passed",
            "--- PASS: TestStartDriveDiscardBoundary",
            "--- PASS: TestDeletedExecPortsAreReused",
            "--- PASS: TestRelaySetupFailure",
            "Session-RequireRelease-mutant expected counterexample",
            "Session-KeepAmbiguous-mutant expected counterexample",
            "Lifecycle-CheckLinks-mutant expected counterexample",
            "Ownership-EnforceCreate-mutant expected counterexample",
        ),
    }
    for marker in markers.get(check, ()):
        if marker not in output:
            raise ValueError(f"{check}: missing expected output {marker!r}")


def check_protocol(output):
    # Re-run the syntactic proof on this checkout, including during audit.
    # A log line or a registry declaration alone cannot confer proof credit.
    source = Path("shim/internal/dockerro/dockerro.go")
    digest = hashlib.sha256(source.read_bytes()).hexdigest()
    expected = f"T-DRO-2 handler {digest}, rejected five protocol mutations"
    replay = subprocess.check_output(
        ["go", "run", "../verification/upgrade.go"], cwd="shim", text=True
    )
    if replay.strip() != expected or output.splitlines().count(expected) != 1:
        raise ValueError("missing or stale T-DRO-2 protocol proof")
    return {
        "source_sha256": digest,
        "assumptions": ["TCB-4"],
        "checker_sha256": hashlib.sha256(
            Path("verification/upgrade.go").read_bytes()
        ).hexdigest(),
    }


def log_record(check, log, registry):
    output = log.read_text()
    validate_log(check, output)
    if check in ("models", "policy"):
        for key in registry["checks"][check]:
            if key not in output:
                raise ValueError(f"missing {key} in {log}")
    record = dict(log=log.name, sha256=hashlib.sha256(log.read_bytes()).hexdigest())
    if check == "policy":
        record["authorization"] = replay("T-AZ-1", output)
        record["forwarding"] = replay("T-DRO-1", output)
        record["protocol"] = check_protocol(output)
        record["worker"] = replay("T-DRO-5", output)
    if check == "models":
        record["capacity"] = replay("T-DRO-3", output)
    if check == "sizing":
        record["caller"] = replay("T-MEM-4", output)
    if check == "standby":
        record["dispatch"] = check_dispatch(output)
    return record


def proof_gaps(registry, certified):
    # Only exact theorem IDs returned by checked proof adapters count.
    # A component (e.g. T-PRT-2/header) cannot certify the enclosing target.
    targets = {k: v for k, v in registry["remaining"].items() if k not in certified}
    bounds = sorted(registry["bounds"].keys() - certified)
    goals = {}
    for key, goal in registry["system"].items():
        missing = sorted(set(goal["needs"]) - certified)
        if key not in certified:
            missing.append(key)
        if missing:
            goals[key] = missing
    return dict(targets=targets, bounds=bounds, system=goals)


def build_report(mode, registry, entries, results):
    security = Path("docs/security/security-model.md")
    assumptions = re.findall(
        r"^\| \*\*((?:TCB|ADV)-\d+)\*\* \|", security.read_text(), re.M
    )
    if sorted(assumptions) != sorted(
        [f"TCB-{i}" for i in range(1, 9)] + [f"ADV-{i}" for i in range(1, 6)]
    ):
        raise ValueError("review changed trust assumptions or adversary classes")
    components = {
        "anneal": "T-PRT-2/header",
        "codec": "T-PRT-2/byte-operations",
        "policy": "T-DRO-1/admission",
        "standby": "T-SHM-1/claimed-configuration",
        "sizing": "T-MEM-4/guest-memory",
        "models": "T-MEM-5/shared-cap-scores",
        "kani": "T-PRT-1/parsed-addresses",
    }
    certified = {scope for check, scope in components.items() if check in results}
    targets = {}
    if "sizing" in results and "models" in results:
        targets["T-MEM-4"] = results["sizing"]["caller"]
    if "policy" in results and "contracts" in results:
        targets["T-AZ-1"] = results["policy"]["authorization"]
        targets["T-DRO-1"] = results["policy"]["forwarding"]
        targets["T-DRO-2"] = results["policy"]["protocol"]
    if "T-DRO-1" in targets and "models" in results:
        targets["T-DRO-3"] = results["models"]["capacity"]
    if "policy" in results and "linux" in results:
        targets["T-DRO-5"] = results["policy"]["worker"]
    if "standby" in results and "linux" in results:
        targets["T-SHM-1"] = results["standby"]["dispatch"]
    gaps = proof_gaps(registry, certified | targets.keys())
    return dict(
        checked_components=sorted(certified),
        checked_targets=targets,
        outstanding=gaps,
        mode=mode,
        revision=subprocess.check_output(
            ["git", "rev-parse", "HEAD"], text=True
        ).strip(),
        assumptions=dict(
            source=str(security),
            ids=assumptions,
            sha256=hashlib.sha256(security.read_bytes()).hexdigest(),
        ),
        system={
            key: dict(**goal, status="open" if key in gaps["system"] else "proved")
            for key, goal in registry["system"].items()
        },
        dirty=bool(subprocess.check_output(["git", "status", "--porcelain"])),
        passed=results,
        skipped=sorted(set(CHECKS) - results.keys()),
        counterexamples={
            "T-MEM-5": "A service can outscore a reserved guest under global pressure. See memadmit.md section 5."
        },
        obligations=entries,
    )


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("mode", choices=("inventory", "local", "all"))
    mode = parser.parse_args().mode
    OUT.mkdir(parents=True, exist_ok=True)
    report = OUT / ("inventory.json" if mode == "inventory" else "report.json")
    report.unlink(missing_ok=True)
    registry = tomllib.loads(Path("verification/obligations.toml").read_text())
    entries = inventory(registry, sorted(Path("docs/specs/formal").glob("*.md")))
    print(
        f"{len(registry['targets'])} targets, {len(registry['bounds'])} known bounds, "
        f"{sum(bool(e['checks']) for e in entries.values())} targets with mapped checks"
    )
    results = {}
    for check in CHECKS:
        if mode == "inventory" or (mode == "local" and check == "anneal"):
            continue
        if mode == "local" and check == "linux" and sys.platform != "linux":
            continue
        log = OUT / f"verify-{check}.log"
        print(f"Running verify-{check}", flush=True)
        with log.open("w") as output:
            run = subprocess.run(
                ["make", f"verify-{check}"], stdout=output, stderr=subprocess.STDOUT
            )
        if run.returncode:
            raise SystemExit(log.read_text())
        results[check] = log_record(check, log, registry)
    data = build_report(mode, registry, entries, results)
    report.write_text(json.dumps(data, indent=2, sort_keys=True) + "\n")
    print(f"Wrote {report}")


if __name__ == "__main__":
    main()
