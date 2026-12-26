CARGO ?= cargo
RUN_DIR ?= run
CYCLES ?= 50

.PHONY: lint build systemvm-upstream-suite third-party-notices third-party-notices-check test contract-generate contract-check contract-test surface-matrix-generate \
	surface-matrix-check behavior-matrix-generate behavior-matrix-check \
	validate-entitlements dev-up dev-down vmlauncher-build systemvm-fetch systemvm-overlay systemvm-prepare systemvm-build systemvm-launch-config \
	systemvm-boot-smoke systemvm-up systemvm-down systemvm-control-suite systemvm-services-suite systemvm-trivial-image docker-up docker-down docker-builder-up docker-builder-down systemvm-builder-suite docker-smoke docker-conformance ports-suite binds-suite data-disk-suite share-notify-selftest share-watch-selftest systemvm-up-shares dns-suite workflow-suite crossarch-suite ctr-conformance ctr-conformance-check ctr-conformance-loop systemvm-reliability systemvm-microvm-suite systemvm-rootfs-suite systemvm-workload-suite systemvm-parity-baseline parity-baseline-check shim-build shim-test systemvm-exec-suite systemvm-shim-suite systemvm-bundle-suite systemvm-restart-suite systemvm-launchapi-suite systemvm-vesperd-suite systemvm-up-snapshot systemvm-snapshot-suite systemvm-replay-suite systemvm-replay-publish behavior-replay-check systemvm-egress-suite systemvm-bounds-suite systemvm-sharenet-suite systemvm-confine-suite systemvm-unfs-suite systemvm-microvm-shares-suite systemvm-microvm-binds-suite systemvm-microvm-size-suite systemvm-docker-microvm-suite systemvm-ga-suite systemvm-soak-suite launcher-config-contract sign nightly phase4-vesper docker-microvm-measure vesper-default-gate vesper-overcommit-check compose-corpus

build:
	$(CARGO) build --bins

# TD-006: formatting and clippy with the pinned toolchain; CI runs it in rust-tests.yml.
lint:
	$(CARGO) fmt --check
	$(CARGO) clippy --all-targets -- -D warnings

test:
	$(CARGO) test

.PHONY: verify-contracts verify-linux verify verify-local verification-report verify-models verify-sizing verify-policy verify-tla
verify:
	python3 -B verification/run.py all

.PHONY: verify-complete
verify-complete: verify
	python3 -B verification/complete.py

verify-local:
	python3 -B verification/run.py local

verification-report:
	python3 -B verification/run.py inventory

verify-models:
	python3 -B verification/callers.py T-DRO-3
	python3 -B verification/callers.py T-PRT-3
	python3 -B verification/rust_checks.py T-PRT-1
	python3 -B verification/rust_checks.py T-PRT-3
	python3 -B verification/bounds.py
	python3 -B verification/shell_checks.py T-MEM-1
	python3 -B verification/shell_checks.py T-MEM-2
	python3 -B verification/callers.py T-MEM-2
	python3 -B verification/shell_checks.py T-SHM-5
	python3 -B verification/callers.py T-SHM-5
	python3 -B verification/shell_checks.py T-VPD-2
	python3 -B verification/shell_checks.py T-VPD-3
	python3 -B verification/shell_semantic.py
	python3 -B -m unittest discover -s verification
	python3 -B verification/models.py
	python3 -B verification/compose.py

verify-contracts:
	python3 -B verification/unfs.py
	python3 -B verification/unfs_cbmc.py
	python3 -B verification/gobra.py ext4
	python3 -B verification/gobra.py ports_policy
	python3 -B verification/callers.py T-UNFS-1
	python3 -B verification/callers.py T-UNFS-3
	python3 -B verification/callers.py T-VOL-2
	python3 -B verification/callers.py T-VOL-3
	python3 -B verification/callers.py T-VOL-4
	python3 -B verification/callers.py T-SHM-4
	python3 -B verification/callers.py T-DRO-4
	python3 -B verification/shell_checks.py T-VOL-1
	python3 -B verification/rust_checks.py T-VPD-1
	$(CARGO) test --test api_contract
	cd shim && go test -count=1 -v ./internal/volumes ./internal/authz ./internal/dockerro ./internal/dockersock/relay ./internal/runcwrap

verify-linux:
	python3 -B verification/callers.py T-SHM-2
	$(CARGO) test --test bounds_helpers the_ledger_refuses_to_shrink_below_current_usage -- --exact --show-output
	cd shim && go test -count=1 -v ./internal/warmpool ./internal/backend ./cmd/vesper-console ./cmd/vesper-docker-ro -run '^Test(WorkerCredentials|WorkerRejectsUnprepared|WarmClaimBeforeDispatch|UnconfiguredWarmControl|VerifyPeerIdentity|Ext4Label|CheckVolumesRefusesABadConfig|CheckPreservedVolumeRefusesStaleReseed)$$'

verify-sizing:
	python3 -B verification/callers.py T-MEM-4
	python3 -B verification/gobra.py sizing
	cd shim && go test -v -tags formal -count=1 ./internal/bundle -run '^Test(ReservedSizingIntervals|SizingInputBounds)$$'

.PHONY: verify-standby
verify-standby:
	cd shim && go run ../verification/standby/main.go
	python3 -B verification/gobra.py standby
	python3 -B verification/standby.py
	cd shim && go test -race -count=1 -v ./cmd/vesper-console -run '^TestConfigureFinality$$'

verify-policy:
	python3 -B verification/callers.py T-AZ-1
	python3 -B verification/callers.py T-AZ-2
	python3 -B verification/callers.py T-AZ-3
	python3 -B verification/callers.py T-DRO-1
	python3 -B verification/callers.py T-DRO-5
	python3 -B verification/callers.py SYS-02
	python3 -B verification/gobra.py worker
	python3 -B verification/gobra.py authz
	cd shim && go run ../verification/upgrade.go
	python3 -B verification/gobra.py policy
	python3 -B verification/policy.py

verify-tla: target/formal-tools/tla2tools.jar
	mkdir -p target/verification
	python3 -B verification/callers.py T-MEM-3
	python3 -B verification/callers.py T-SHM-3
	python3 -B verification/tla/check.py
	cd shim && go test -count=1 -v ./internal/task -run '^Test(DeletedExecPortsAreReused|StartDriveDiscardBoundary|RelaySetupFailure)$$'

target/formal-tools/tla2tools.jar:
	mkdir -p $(@D)
	curl --fail --silent --show-error --location --retry 3 https://github.com/tlaplus/tlaplus/releases/download/v1.7.4/tla2tools.jar -o "$@.tmp"
	mv "$@.tmp" "$@"

.PHONY: verify-udp verify-anneal verify-kani verify-wire verify-codec
verify-udp: verify-anneal verify-kani verify-wire verify-codec

verify-codec:
	python3 -B verification/verus.py
	python3 -B verification/gobra.py codec

verify-kani:
	mkdir -p target/verification
	kani --target-dir target/verification --output-format terse verification/udp/kani.rs
	kani --target-dir target/verification --output-format terse verification/addresses.rs
	kani --target-dir target/verification --output-format terse verification/api_guards.rs

verify-mutations:
	mkdir -p target/verification
	python3 -B verification/mutate.py

verify-wire:
	mkdir -p target/verification
	python3 -B verification/callers.py T-PRT-2
	python3 -B verification/rust_checks.py T-PRT-2
	rustc --edition 2024 -O verification/udp/wire.rs -o target/verification/wire
	cd shim && VESPER_WIRE_DRIVER="$(CURDIR)/target/verification/wire" go test -v -count=1 -tags formal ./internal/udpframe
	cd shim && go test -count=1 ./cmd/vesper-udp-relay
	cd shim && go build -o ../target/verification/relay ./cmd/vesper-udp-relay
	python3 -B verification/udp/relay.py
	$(CARGO) test --lib ports::

verify-anneal:
	mkdir -p target/verification
	python3 verification/udp/check.py

contract-generate:
	$(CARGO) run --bin contractgen -- --mode generate

contract-check:
	$(CARGO) run --bin contractgen -- --mode check

contract-test: contract-check
	$(CARGO) test --test api_contract --test contract_golden

surface-matrix-generate:
	$(CARGO) run --bin baselinectl -- --mode generate-api-matrix

surface-matrix-check:
	$(CARGO) run --bin baselinectl -- --mode validate-api-matrix

behavior-matrix-generate:
	$(CARGO) run --bin baselinectl -- --mode generate-api-behavior-matrix

behavior-matrix-check:
	$(CARGO) run --bin baselinectl -- --mode validate-api-behavior-matrix

validate-entitlements:
	bash scripts/ci/validate-entitlements.sh

dev-up:
	bash scripts/macos/dev-up.sh

dev-down:
	bash scripts/macos/dev-down.sh

# Host binaries: ad hoc, hardened runtime, their plists (ADR 0012).
sign:
	cargo build -q --bins
	bash scripts/macos/sign.sh debug

vmlauncher-build:
	bash scripts/macos/build-vmlauncher.sh

systemvm-fetch:
	bash scripts/systemvm/fetch-image.sh

systemvm-overlay:
	bash scripts/systemvm/fetch-packages.sh
	bash scripts/systemvm/build-overlay.sh

systemvm-prepare: systemvm-fetch systemvm-overlay systemvm-launch-config vmlauncher-build

systemvm-build:
	bash scripts/systemvm/build-image.sh

systemvm-launch-config:
	bash scripts/systemvm/generate-launch-config.sh

systemvm-boot-smoke:
	bash scripts/systemvm/boot-smoke.sh

systemvm-up:
	bash scripts/systemvm/up.sh

systemvm-down:
	bash scripts/systemvm/down.sh

systemvm-control-suite:
	$(CARGO) run --bin systemvmctl -- control suite

systemvm-services-suite:
	$(CARGO) run --bin systemvmctl -- control services-suite

systemvm-microvm-suite:
	$(CARGO) run --bin systemvmctl -- control microvm-suite

systemvm-sharenet-suite:
	$(CARGO) run --bin systemvmctl -- control sharenet-suite

systemvm-rootfs-suite:
	$(CARGO) run --bin systemvmctl -- control rootfs-suite

systemvm-workload-suite:
	$(CARGO) run --bin systemvmctl -- control workload-suite

systemvm-parity-baseline:
	bash scripts/systemvm/parity-baseline.sh $(PERF_CYCLES) $(PARITY_FLAGS)

shim-build:
	bash scripts/systemvm/build-shim.sh

shim-test:
	cd shim && go vet ./... && go test -count=1 ./...

systemvm-exec-suite:
	$(CARGO) run --bin systemvmctl -- control exec-suite

systemvm-shim-suite:
	$(CARGO) run --bin systemvmctl -- control shim-suite

systemvm-bundle-suite:
	$(CARGO) run --bin systemvmctl -- control bundle-suite

systemvm-restart-suite:
	$(CARGO) run --bin systemvmctl -- control restart-suite

systemvm-launchapi-suite:
	$(CARGO) run --bin systemvmctl -- control launchapi-suite

systemvm-vesperd-suite:
	$(CARGO) build --bin vesperd
	bash scripts/macos/sign.sh debug vesperd
	$(CARGO) run --bin systemvmctl -- control vesperd-suite

# ADR 0007 slice 5: the snapshot suite stages files from run/vesperd-share, so the System VM must share it.
systemvm-up-snapshot:
	mkdir -p run/vesperd-share
	VESPER_SHARES="$(CURDIR)/run/vesperd-share" bash scripts/systemvm/generate-launch-config.sh
	bash scripts/systemvm/up.sh

# GH #172: the upstream Firecracker suite on Backend A (about 80 min; restarts the System VM with 4 vCPUs and 8 GiB,
# then restores it). UPSTREAM_ARGS selects tests for a quick run, e.g. integration_tests/functional/test_api.py.
systemvm-upstream-suite:
	bash scripts/systemvm/upstream-suite/run.sh $(UPSTREAM_ARGS)

systemvm-snapshot-suite:
	$(CARGO) build --bin vesperd
	bash scripts/macos/sign.sh debug vesperd
	$(CARGO) run --bin systemvmctl -- control snapshot-suite

# ADR 0007 slice 6: replay the behaviour matrix through vesperd on Backend A, one microVM per case
# (needs make systemvm-up-snapshot). The publish target also rewrites the committed report.
systemvm-replay-suite:
	$(CARGO) build --bin vesperd
	bash scripts/macos/sign.sh debug vesperd
	$(CARGO) run --bin systemvmctl -- control replay-suite

systemvm-replay-publish:
	$(CARGO) build --bin vesperd
	bash scripts/macos/sign.sh debug vesperd
	$(CARGO) run --bin systemvmctl -- control replay-suite --publish docs/generated/backend-a-behavior-replay.json

# ADR 0008: vesperd --network nat guests probe their egress from inside (needs make systemvm-up and docker running).
systemvm-bounds-suite:
	$(CARGO) build --bin vesperd
	bash scripts/macos/sign.sh debug vesperd
	$(CARGO) run --bin systemvmctl -- control bounds-suite

systemvm-egress-suite:
	$(CARGO) build --bin vesperd
	bash scripts/macos/sign.sh debug vesperd
	$(CARGO) run --bin systemvmctl -- control egress-suite

# The replay scripts cover the matrix exactly and reproduce it on the model backend (runs in CI with cargo test).
behavior-replay-check:
	$(CARGO) test --test api_replay

parity-baseline-check:
	python3 -I scripts/systemvm/parity_baseline_report.py --self-test
	python3 -I scripts/systemvm/parity_baseline_report.py --validate docs/specs/backend-a-parity-baseline.json

systemvm-trivial-image:
	bash scripts/systemvm/build-trivial-image.sh

docker-up:
	bash scripts/systemvm/docker-up.sh

docker-down:
	bash scripts/systemvm/docker-down.sh

# TD-107, D-122: BuildKit for `docker build`: a rootless buildkitd in a vesper microVM, given to the Docker CLI as the
# buildx builder `vesper` through `docker exec` (needs `make docker-up`; export BUILDX_BUILDER=vesper for plain
# `docker build`). docker-builder-down removes the builder and the container and keeps the cache volume.
docker-builder-up:
	bash scripts/systemvm/builder-up.sh

docker-builder-down:
	bash scripts/systemvm/builder-down.sh

# The builder suite: 7 steps with a builder of its own (needs `make systemvm-up docker-up` and the network).
systemvm-builder-suite:
	bash scripts/systemvm/builder-suite.sh

docker-smoke:
	bash scripts/systemvm/docker-smoke.sh

docker-conformance:
	bash scripts/systemvm/docker-conformance.sh

ports-suite:
	bash scripts/systemvm/ports-suite.sh

# Regenerate the launch config with the three bind-mount test shares (rw watched, ro, rw :nowatch) and boot (GH #29, GH #150).
systemvm-up-shares:
	mkdir -p run/WOR-39/share run/WOR-39/share-ro run/WOR-39/share-nowatch
	VESPER_SHARES="$(CURDIR)/run/WOR-39/share $(CURDIR)/run/WOR-39/share-ro:ro $(CURDIR)/run/WOR-39/share-nowatch:nowatch" bash scripts/systemvm/generate-launch-config.sh
	bash scripts/systemvm/up.sh

binds-suite:
	bash scripts/systemvm/binds-suite.sh

# Persistent System VM data disk (GH #164): restarts the System VM itself; needs `make docker-up`.
data-disk-suite:
	bash scripts/systemvm/data-disk-suite.sh

# GH #194 / ADR 0010: no container is root on the System VM. Restarts the System VM twice at the end.
systemvm-confine-suite:
	bash scripts/systemvm/confine-suite.sh

systemvm-unfs-suite:
	bash scripts/systemvm/unfs-suite.sh

systemvm-microvm-shares-suite:
	bash scripts/systemvm/microvm-shares-suite.sh

systemvm-microvm-binds-suite:
	bash scripts/systemvm/microvm-binds-suite.sh

# TD-048: a shim microVM sized by the task's memory and CPU limits.
systemvm-microvm-size-suite:
	bash scripts/systemvm/microvm-size-suite.sh

# ADR 0011 slice 2: docker run --runtime vesper on the default bridge (needs make systemvm-up && make docker-up).
systemvm-docker-microvm-suite:
	bash scripts/systemvm/docker-microvm-suite.sh

# M3.3 / TD-047: rate-limiter conformance, logger/metrics pipes, idle System VM memory, fio & iperf3 baselines,
# and sudden-stop crash recovery (needs make systemvm-up-snapshot && make docker-up).
systemvm-ga-suite:
	bash scripts/systemvm/ga-verify-suite.sh

# M3.3 / TD-047: mixed-lifecycle soak harness (defaults: SOAK_DURATION_S=86400, SOAK_CONTAINERS=100).
systemvm-soak-suite:
	bash scripts/systemvm/soak-suite.sh

# Path policy of the guest's share notification sink (GH #150); runs without a System VM.
share-notify-selftest:
	bash scripts/systemvm/share-notify-selftest.sh

# The launcher's share watcher in dry-run mode (GH #150); macOS, needs `make vmlauncher-build`, no VM.
share-watch-selftest:
	bash scripts/macos/share-watch-selftest.sh

# The launch config's JSON contract (TD-044); macOS, needs `make vmlauncher-build`, no VM.
launcher-config-contract:
	bash scripts/macos/launcher-config-contract.sh

dns-suite:
	bash scripts/systemvm/dns-suite.sh

workflow-suite:
	bash scripts/systemvm/workflow-suite.sh

crossarch-suite:
	bash scripts/systemvm/crossarch-suite.sh

# ADR 0011 slice 4b: the Phase 4 suites with every container in a microVM (VESPER_DOCKER_RUNTIME=vesper through
# scripts/systemvm/docker-runtime.sh); a failing step must be a recorded deviation. Needs systemvm-up-shares, docker-up.
phase4-vesper:
	bash scripts/systemvm/phase4-vesper.sh

# ADR 0011 slice 4c: run and stop latency (runc and vesper), density, containerd restart and an exit while it is down.
docker-microvm-measure:
	bash scripts/systemvm/docker-microvm-measure.sh

# D-099: the owner's gate for vesper as dockerd's default, measured with vesper as the real default (restarts the
# System VM twice and restores its launch config).
vesper-default-gate:
	bash scripts/systemvm/vesper-default-gate.sh

# D-119: 15 real open-source Compose stacks, unchanged, with vesper as dockerd's default (restarts the System VM with
# 4 CPUs, 8 GiB and run/compose-corpus shared, then restores its launch config). Builds go to a builder microVM of
# the corpus's own (TD-107). STACKS names some of them.
compose-corpus:
	bash scripts/systemvm/compose-corpus.sh $(STACKS)

vesper-overcommit-check:
	bash scripts/systemvm/vesper-overcommit-check.sh

ctr-conformance:
	bash scripts/systemvm/ctr-conformance.sh $(CTR_FLAGS)

ctr-conformance-loop:
	bash scripts/systemvm/ctr-conformance-loop.sh $(LOOP_N) $(LOOP_LIMIT)

ctr-conformance-check:
	python3 -I scripts/systemvm/ctr_conformance_report.py --self-test
	python3 -I scripts/systemvm/ctr_conformance_report.py --validate docs/specs/ctr-conformance-baseline.json

systemvm-reliability:
	bash scripts/systemvm/reliability-suite.sh $(CYCLES)

# TD-005: the reliability suite and the System VM suites on this Mac, as one evidence bundle (PUBLISH=1 copies it to
# docs/generated/nightly/ to commit; docs/operate/nightly-evidence.md).
nightly:
	bash scripts/systemvm/nightly.sh

third-party-notices:
	python3 scripts/licenses/third_party_notices.py

third-party-notices-check:
	python3 scripts/licenses/third_party_notices.py --check
