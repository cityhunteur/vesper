"""Join the proof catalogue to this run's evidence. Never reuse a past result."""

import argparse
import hashlib
import json
from pathlib import Path
import re
import subprocess
import sys
import tomllib

from bounds import check_all as check_bounds
from callers import replay
from oom import replay as replay_oom
from rust_checks import replay as replay_rust
from shell_checks import replay as replay_shell
from shell_semantic import replay as replay_shell_semantic
from standby import check_dispatch
from unfs import replay_c as replay_unfs_c
from unfs_cbmc import replay as replay_unfs_cbmc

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
            "proved (model) T-MEM-5 global runaway-daemon tightness witness",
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
            "proved (model) T-PRT-2 cross-language header and validity agreement",
            "proved (model) T-PRT-2 async error terminates without desynchronisation",
            "proved (model) SYS-01 composition: only loopback clients reach published services",
            "verified non-circular (3 load-bearing components) SYS-01 composition: only loopback clients reach published services",
            "proved (model) T-AZ-2 vesper create rejects every prohibited host escape",
            "proved (model) T-AZ-3 create vesper preserves disjointness",
            "proved (model) T-AZ-3 create other preserves disjointness",
            "proved (model) T-AZ-3 start vesper preserves disjointness",
            "proved (model) T-AZ-3 start other preserves disjointness",
            "proved (model) SYS-03 composition: Docker policy preserves runtime isolation",
            "verified non-circular (3 load-bearing components) SYS-03 composition: Docker policy preserves runtime isolation",
            "proved (model) T-UNFS-2 broken list refuses every mutating RPC",
            "proved (model) T-UNFS-1 conditional read-only non-mutation",
            "proved (model) SYS-04 composition: shared files respect read-only policy",
            "verified non-circular (3 load-bearing components) SYS-04 composition: shared files respect read-only policy",
            "proved (model) T-VOL-3 guest rejects bad magic, wrong label, or dirty read-only volume",
            "proved (model) T-VOL-2 generation mismatch preserves image and blocks silent reseed",
            "proved (model) T-VOL-4 clean EXIT implies all flushes succeeded",
            "proved (model) SYS-05 composition: volume ownership and data survive task transitions",
            "verified non-circular (6 load-bearing components) SYS-05 composition: volume ownership and data survive task transitions",
            "proved (model) SYS-06 composition: memory admission conserves reservations",
            "verified non-circular (4 load-bearing components) SYS-06 composition: memory admission conserves reservations",
            "proved (model) SYS-07 composition: tasks preserve execution and session identity",
            "verified non-circular (5 load-bearing components) SYS-07 composition: tasks preserve execution and session identity",
            "proved (model) SYS-08 composition: network leases and DNS preserve isolation",
            "verified non-circular (4 load-bearing components) SYS-08 composition: network leases and DNS preserve isolation",
            "proved (model) SYS-09 composition: control-plane replies preserve the baseline contract",
            "verified non-circular (4 load-bearing components) SYS-09 composition: control-plane replies preserve the baseline contract",
            "proved (model) SYS-10 composition: finite requests retain capacity and can progress",
            "verified non-circular (5 load-bearing components) SYS-10 composition: finite requests retain capacity and can progress",
            "T-MEM-1 hermetic vesper-memadmit execution verified (10 scenarios)",
            "T-VPD-2 hermetic vesper-agent execution verified (6 scenarios)",
            "T-VPD-3 hermetic vesper-vesperd execution verified (tap, CIDR, pick_idx, /30 pool, 15 DENY4)",
            "T-VOL-1 hermetic hard-link exclusivity verified (acquire, busy reject, release, re-acquire)",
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
            "T-UNFS-1 T-UNFS-2 CBMC symbolic verification passed",
            "T-UNFS-1 CBMC active-eviction mutant rejected",
            "T-UNFS-2 CBMC parser mutant rejected",
            "Go ext4 verified",
            "Go ext4 mutant rejected",
            "Go ports_policy verified",
            "Go ports_policy mutant rejected",
            "test all_pinned_routes_are_reachable ... ok",
            "test documented_preboot_only_routes_reject_after_start ... ok",
            "test documented_postboot_only_routes_reject_before_start ... ok",
            "test unknown_route_404_stamps_baseline_revision ... ok",
            "test error_paths_all_stamp_baseline_revision ... ok",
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
            "--- PASS: TestRelayToDockerROPreservesState",
            "--- PASS: TestRelayReclaimsSlotsWhenUpstreamCloses",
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
            "Checking harness body_limit_exact_boundary",
            "Checking harness state_guard_complete_matrix",
            "Checking harness memory_hotplug_bounds_sound_through_64gib",
            "2 successfully verified harnesses, 0 failures, 2 total",
            "4 successfully verified harnesses, 0 failures, 4 total",
        ),
        "policy": (
            "Go policy verified",
            "Go policy mutant rejected",
            "Go worker verified",
            "Go worker mutant rejected",
            "Go authz verified",
            "Go authz mutant rejected",
            "proved (model) T-AZ-1 envelope exact bound",
            "proved (model) T-AZ-1 default deny",
            "proved (model) T-AZ-1 first matching check cannot be bypassed",
            "proved (model) T-DRO-1 allowed methods",
            "proved (model) T-DRO-1 route segments preserve URL boundaries",
            "proved (model) SYS-02 composition: read-only Docker clients cannot mutate state",
            "verified non-circular (4 load-bearing components) SYS-02 composition: read-only Docker clients cannot mutate state",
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
            "Progress passed",
            "--- PASS: TestStartDriveDiscardBoundary",
            "--- PASS: TestDeletedExecPortsAreReused",
            "--- PASS: TestRelaySetupFailure",
            "Session-RequireRelease-mutant expected counterexample",
            "Session-KeepAmbiguous-mutant expected counterexample",
            "Lifecycle-CheckLinks-mutant expected counterexample",
            "Ownership-EnforceCreate-mutant expected counterexample",
            "Progress-GraceReclaims-mutant expected temporal counterexample",
            "Progress-EnforceStreamCap-mutant expected temporal counterexample",
            "Progress-EnforceControlReserve-mutant expected temporal counterexample",
            "Progress-EnforceLockOrder-mutant expected temporal counterexample",
            "Progress-EnforceDeadline-mutant expected counterexample",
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
        record["az2"] = replay("T-AZ-2", output)
        record["az3"] = replay("T-AZ-3", output)
        record["forwarding"] = replay("T-DRO-1", output)
        record["protocol"] = check_protocol(output)
        record["worker"] = replay("T-DRO-5", output)
        record["sys02"] = replay("SYS-02", output)
    if check == "models":
        record["capacity"] = replay("T-DRO-3", output)
        record["prt1_rust"] = replay_rust("T-PRT-1", output)
        record["prt3_go"] = replay("T-PRT-3", output)
        record["prt3_rust"] = replay_rust("T-PRT-3", output)
        record["mem1"] = replay_shell("T-MEM-1", output)
        record["mem2_shell"] = replay_shell("T-MEM-2", output)
        record["mem2_go"] = replay("T-MEM-2", output)
        record["mem5"] = replay_oom(output)
        record["shm5_shell"] = replay_shell("T-SHM-5", output)
        record["shm5_go"] = replay("T-SHM-5", output)
        record["vpd2"] = replay_shell("T-VPD-2", output)
        record["vpd3"] = replay_shell("T-VPD-3", output)
        record["shell_semantic"] = replay_shell_semantic(output)
        record["bounds"] = check_bounds()
    if check == "wire":
        record["prt2_go"] = replay("T-PRT-2", output)
        record["prt2_rust"] = replay_rust("T-PRT-2", output)
    if check == "contracts":
        record["unfs1_c"] = replay_unfs_c("T-UNFS-1", output)
        record["unfs1_go"] = replay("T-UNFS-1", output)
        record["unfs2_c"] = replay_unfs_c("T-UNFS-2", output)
        record["unfs_cbmc"] = replay_unfs_cbmc(output)
        record["unfs3"] = replay("T-UNFS-3", output)
        record["vol1"] = replay_shell("T-VOL-1", output)
        record["vol2"] = replay("T-VOL-2", output)
        record["vol3"] = replay("T-VOL-3", output)
        record["vol4"] = replay("T-VOL-4", output)
        record["shm4"] = replay("T-SHM-4", output)
        record["dro4"] = replay("T-DRO-4", output)
        record["vpd1"] = replay_rust("T-VPD-1", output)
    if check == "tla":
        record["mem3"] = replay("T-MEM-3", output)
        record["shm3"] = replay("T-SHM-3", output)
    if check == "linux":
        record["shm2"] = replay("T-SHM-2", output)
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


# Honest verification-method tier for every target so report.json and
# complete.py never conflate AST/contract tests with deductive machine proofs.
ASSURANCE_TIERS = {
    "T-PRT-1": "deductive_and_smt",
    "T-PRT-2": "deductive_and_smt",
    "T-PRT-3": "model_and_contract_checks",
    "T-DRO-1": "deductive_and_smt",
    "T-DRO-2": "model_and_contract_checks",
    "T-DRO-3": "model_and_contract_checks",
    "T-DRO-4": "model_and_contract_checks",
    "T-DRO-5": "deductive_and_smt",
    "T-AZ-1": "model_and_contract_checks",
    "T-AZ-2": "deductive_and_smt",
    "T-AZ-3": "deductive_and_smt",
    "T-UNFS-1": "bounded_symbolic",
    "T-UNFS-2": "bounded_symbolic",
    "T-UNFS-3": "model_and_contract_checks",
    "T-VOL-1": "hermetic_execution_and_smt",
    "T-VOL-2": "model_and_contract_checks",
    "T-VOL-3": "deductive_and_smt",
    "T-VOL-4": "model_and_contract_checks",
    "T-MEM-1": "hermetic_execution_and_smt",
    "T-MEM-2": "model_and_contract_checks",
    "T-MEM-3": "model_and_contract_checks",
    "T-MEM-4": "deductive_and_smt",
    "T-MEM-5": "hermetic_execution_and_smt",
    "T-SHM-1": "deductive_and_smt",
    "T-SHM-2": "model_and_contract_checks",
    "T-SHM-3": "deductive_and_smt",
    "T-SHM-4": "deductive_and_smt",
    "T-SHM-5": "model_and_contract_checks",
    "T-VPD-1": "deductive_and_smt",
    "T-VPD-2": "hermetic_execution_and_smt",
    "T-VPD-3": "hermetic_execution_and_smt",
}


def validate_assumptions_register(registry, targets, system_proofs, *, reg_data=None):
    reg_path = Path("verification/assumptions.toml")
    doc_path = Path("docs/specs/formal/assumptions.md")
    data = reg_data if reg_data is not None else tomllib.loads(reg_path.read_text())
    doc_text = doc_path.read_text()
    tcb_ids = set(data["tcb"].keys())
    if tcb_ids != {f"TCB-{i}" for i in range(1, 9)}:
        raise ValueError("assumptions.toml missing TCB-1..TCB-8 entries")
    if set(data["accepted_bounds"].keys()) != set(registry["bounds"].keys()):
        raise ValueError("assumptions.toml accepted_bounds differs from obligations.toml bounds")
    expected_cgs = registry.get("conditional_guarantees", {})
    if not expected_cgs:
        raise ValueError("obligations.toml missing [conditional_guarantees] pin table")
    actual_cgs = data.get("conditional_guarantees", {})
    if set(actual_cgs.keys()) != set(expected_cgs.keys()):
        raise ValueError(
            "assumptions.toml conditional_guarantees differs from obligations.toml: "
            f"missing={sorted(set(expected_cgs) - set(actual_cgs))} "
            f"extra={sorted(set(actual_cgs) - set(expected_cgs))}"
        )
    for cg_id, pin in expected_cgs.items():
        entry = actual_cgs[cg_id]
        if entry.get("target") != pin["target"] or entry.get("target") not in registry["targets"]:
            raise ValueError(f"{cg_id}: target mismatch against obligations.toml")
        if (
            not entry.get("decision")
            or not entry.get("condition")
            or entry.get("status") != "accepted"
        ):
            raise ValueError(f"{cg_id}: incomplete or unaccepted conditional guarantee entry")
    for aid in sorted(tcb_ids | set(actual_cgs) | set(data["accepted_bounds"])):
        if f"`{aid}`" not in doc_text:
            raise ValueError(f"assumptions.md missing documentation for {aid}")
    for section in (targets, system_proofs):
        for key, item in section.items():
            for a in item.get("assumptions", ()):
                if a not in tcb_ids:
                    raise ValueError(f"{key}: undeclared assumption {a}")
    return {
        "register": str(reg_path),
        "register_sha256": hashlib.sha256(reg_path.read_bytes()).hexdigest(),
        "doc": str(doc_path),
        "doc_sha256": hashlib.sha256(doc_path.read_bytes()).hexdigest(),
        "conditional_guarantees": sorted(actual_cgs.keys()),
        "accepted_bounds": sorted(data["accepted_bounds"].keys()),
    }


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
        if "models" in results:
            targets["T-AZ-2"] = results["policy"]["az2"]
        if "models" in results and "tla" in results:
            targets["T-AZ-3"] = results["policy"]["az3"]
    if "T-DRO-1" in targets and "models" in results:
        targets["T-DRO-3"] = results["models"]["capacity"]
    if "policy" in results and "linux" in results:
        targets["T-DRO-5"] = results["policy"]["worker"]
    if "standby" in results and "linux" in results:
        targets["T-SHM-1"] = results["standby"]["dispatch"]
    if "kani" in results and "models" in results and "wire" in results:
        targets["T-PRT-1"] = results["models"]["prt1_rust"]
    if (
        "anneal" in results
        and "codec" in results
        and "kani" in results
        and "wire" in results
        and "models" in results
    ):
        targets["T-PRT-2"] = {
            "go": results["wire"]["prt2_go"],
            "rust": results["wire"]["prt2_rust"],
            "assumptions": ["TCB-1", "TCB-3", "TCB-4"],
        }
    if "models" in results and "wire" in results:
        targets["T-PRT-3"] = {
            "go": results["models"]["prt3_go"],
            "rust": results["models"]["prt3_rust"],
            "assumptions": ["TCB-1", "TCB-3", "TCB-4"],
        }
    if "contracts" in results and "models" in results:
        targets["T-UNFS-1"] = {
            "c": results["contracts"]["unfs1_c"],
            "cbmc": results["contracts"]["unfs_cbmc"],
            "go": results["contracts"]["unfs1_go"],
            "assumptions": ["TCB-1", "TCB-3", "TCB-4", "TCB-5", "TCB-6"],
        }
        targets["T-UNFS-2"] = {
            "c": results["contracts"]["unfs2_c"],
            "cbmc": results["contracts"]["unfs_cbmc"],
            "assumptions": ["TCB-3", "TCB-6"],
        }
        if "tla" in results:
            targets["T-UNFS-3"] = results["contracts"]["unfs3"]
            targets["T-VOL-1"] = results["contracts"]["vol1"]
            targets["T-VOL-4"] = results["contracts"]["vol4"]
            targets["T-SHM-4"] = results["contracts"]["shm4"]
        if "linux" in results:
            targets["T-VOL-2"] = results["contracts"]["vol2"]
            targets["T-VOL-3"] = results["contracts"]["vol3"]
    if "models" in results and "linux" in results:
        targets["T-MEM-1"] = results["models"]["mem1"]
    if "models" in results:
        targets["T-MEM-2"] = {
            "shell": results["models"]["mem2_shell"],
            "go": results["models"]["mem2_go"],
            "assumptions": ["TCB-3", "TCB-4"],
        }
        targets["T-MEM-5"] = results["models"]["mem5"]
        targets["T-SHM-5"] = {
            "shell": results["models"]["shm5_shell"],
            "go": results["models"]["shm5_go"],
            "assumptions": ["TCB-3", "TCB-4", "TCB-5"],
        }
        targets["T-VPD-2"] = results["models"]["vpd2"]
        targets["T-VPD-3"] = results["models"]["vpd3"]
    if "tla" in results:
        targets["T-MEM-3"] = results["tla"]["mem3"]
        targets["T-SHM-3"] = results["tla"]["shm3"]
    if "linux" in results:
        targets["T-SHM-2"] = results["linux"]["shm2"]
    if "contracts" in results:
        targets["T-DRO-4"] = results["contracts"]["dro4"]
        if "kani" in results:
            targets["T-VPD-1"] = results["contracts"]["vpd1"]
    bound_dispositions = results["models"]["bounds"] if "models" in results else {}
    certified_all = certified | targets.keys() | bound_dispositions.keys()
    system_proofs = {}
    if (
        set(registry["system"]["SYS-01"]["needs"]) <= certified_all
        and "models" in results
    ):
        system_proofs["SYS-01"] = {
            "compose": "verification/compose.py",
            "assumptions": ["TCB-1", "TCB-2", "TCB-3", "TCB-4"],
        }
    if (
        set(registry["system"]["SYS-02"]["needs"]) <= certified_all
        and "policy" in results
        and "contracts" in results
    ):
        system_proofs["SYS-02"] = results["policy"]["sys02"]
    if (
        set(registry["system"]["SYS-03"]["needs"]) <= certified_all
        and "policy" in results
        and "models" in results
        and "tla" in results
    ):
        system_proofs["SYS-03"] = {
            "compose": "verification/compose.py",
            "assumptions": ["TCB-3", "TCB-4", "TCB-6"],
        }
    if (
        set(registry["system"]["SYS-04"]["needs"]) <= certified_all
        and "contracts" in results
        and "models" in results
        and "tla" in results
    ):
        system_proofs["SYS-04"] = {
            "compose": "verification/compose.py",
            "assumptions": ["TCB-1", "TCB-3", "TCB-4", "TCB-5", "TCB-6"],
        }
    if (
        set(registry["system"]["SYS-05"]["needs"]) <= certified_all
        and "contracts" in results
        and "models" in results
        and "tla" in results
        and "linux" in results
    ):
        system_proofs["SYS-05"] = {
            "compose": "verification/compose.py",
            "assumptions": ["TCB-3", "TCB-4", "TCB-5", "TCB-7"],
        }
    if (
        set(registry["system"]["SYS-06"]["needs"]) <= certified_all
        and "models" in results
        and "sizing" in results
        and "tla" in results
        and "linux" in results
    ):
        system_proofs["SYS-06"] = {
            "compose": "verification/compose.py",
            "assumptions": ["TCB-3", "TCB-4"],
        }
    if (
        set(registry["system"]["SYS-07"]["needs"]) <= certified_all
        and "standby" in results
        and "contracts" in results
        and "models" in results
        and "tla" in results
        and "linux" in results
    ):
        system_proofs["SYS-07"] = {
            "compose": "verification/compose.py",
            "assumptions": ["TCB-3", "TCB-4", "TCB-5", "TCB-7"],
        }
    if (
        set(registry["system"]["SYS-08"]["needs"]) <= certified_all
        and "models" in results
    ):
        system_proofs["SYS-08"] = {
            "compose": "verification/compose.py",
            "assumptions": ["TCB-3", "TCB-4", "TCB-5"],
        }
    if (
        set(registry["system"]["SYS-09"]["needs"]) <= certified_all
        and "contracts" in results
        and "models" in results
    ):
        system_proofs["SYS-09"] = {
            "compose": "verification/compose.py",
            "assumptions": ["TCB-4"],
        }
    if (
        set(registry["system"]["SYS-10"]["needs"]) <= certified_all
        and "contracts" in results
        and "models" in results
        and "policy" in results
        and "tla" in results
        and "wire" in results
    ):
        system_proofs["SYS-10"] = {
            "compose": "verification/compose.py",
            "temporal_liveness": "verification/tla/Progress.tla",
            "assumptions": ["TCB-1", "TCB-3", "TCB-4", "TCB-6"],
        }
    gaps = proof_gaps(registry, certified_all | system_proofs.keys())
    assumptions_register = validate_assumptions_register(registry, targets, system_proofs)
    if set(ASSURANCE_TIERS.keys()) != set(registry["targets"].keys()):
        raise ValueError("ASSURANCE_TIERS must classify every target in obligations.toml")
    tier_counts = {}
    for k in sorted(targets):
        tier = ASSURANCE_TIERS[k]
        tier_counts[tier] = tier_counts.get(tier, 0) + 1
    cg_by_sys = {}
    for cg_id, pin in registry["conditional_guarantees"].items():
        for sys_id in pin.get("system", ()):
            cg_by_sys.setdefault(sys_id, []).append(cg_id)
    return dict(
        checked_components=sorted(certified),
        checked_targets=targets,
        assurance_tiers={k: ASSURANCE_TIERS[k] for k in sorted(targets)},
        coverage_summary=dict(
            tier_counts=tier_counts,
            open_refinements={k: registry["remaining"][k] for k in sorted(targets)},
            claim_level="conditional_assurance_with_documented_bounds",
        ),
        bound_dispositions=bound_dispositions,
        checked_system=system_proofs,
        assumptions_register=assumptions_register,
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
            key: dict(
                **goal,
                status="open" if key in gaps["system"] else "verified_conditional",
                conditional_guarantees=sorted(cg_by_sys.get(key, ())),
            )
            for key, goal in registry["system"].items()
        },
        dirty=bool(subprocess.check_output(["git", "status", "--porcelain"])),
        passed=results,
        skipped=sorted(set(CHECKS) - results.keys()),
        counterexamples={},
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
