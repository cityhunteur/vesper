# Homebrew formula for Vesper (TD-046, TD-121).
# v0.1.0-rc.1 is an ad-hoc hardened-runtime pre-release; Apple Developer ID signing and notarisation
# are supported via scripts/release/build-release.sh once a Developer ID Application certificate is installed.
class Vesper < Formula
  desc "Firecracker-compatible microVM control plane and isolated Docker runtime for Apple silicon"
  homepage "https://github.com/cityhunteur/vesper"
  url "https://github.com/cityhunteur/vesper/archive/refs/tags/v0.1.0-rc.1.tar.gz"
  sha256 "f8bbd50ed7e7b113251254ec0d3ee8ecbd440f652667ed26c5c760e40dc662ff"
  license "BUSL-1.1"
  head "https://github.com/cityhunteur/vesper.git", branch: "main"

  depends_on arch: :arm64
  depends_on macos: :sequoia
  depends_on "go" => :build
  depends_on "python@3.12" => :build
  depends_on "rust" => :build

  def install
    system "cargo", "build", "--release", "--bins"
    bin.install "target/release/vesper"
    bin.install "target/release/vesperd"
    bin.install "target/release/vesper-proxy"
    bin.install "target/release/systemvmctl"

    system "swift", "build", "-c", "release", "--package-path", "launcher"
    libexec.install "launcher/.build/release/vesper-vmlauncher"

    # Ad-hoc sign with the approved minimal entitlements (no Developer ID until owner cuts a release).
    system "/usr/bin/codesign", "--force", "--sign", "-", "--options", "runtime",
           "--entitlements", "packaging/macos/vesper-vmlauncher.entitlements",
           libexec/"vesper-vmlauncher"
    system "/usr/bin/codesign", "--force", "--sign", "-", "--options", "runtime",
           "--entitlements", "packaging/macos/vesperd.entitlements",
           bin/"vesperd"
    system "/usr/bin/codesign", "--force", "--sign", "-", "--options", "runtime",
           "--entitlements", "packaging/macos/vesper-proxy.entitlements",
           bin/"vesper-proxy"

    system "bash", "scripts/systemvm/build-shim.sh"
    pkgshare.install "scripts", "packaging"
    (pkgshare/"docs").install "docs/specs"
    (pkgshare/"build").install "build/shim"
    (pkgshare/"systemvm").install "systemvm/overlay"
    (pkgshare/"third_party").install "third_party/unfs3"
  end

  service do
    run [opt_bin/"vesper", "start", "--no-context"]
    environment_variables VESPER_ROOT: opt_pkgshare
    keep_alive crashed: true
    log_path var/"log/vesper.log"
    error_log_path var/"log/vesper.err.log"
  end

  def caveats
    <<~EOS
      Vesper Backend A requires an Apple M3+ Mac running macOS 15+ (nested virtualization).
      Binaries in v0.1.0-rc.1 are ad-hoc signed with hardened runtime entitlements.

      Quick start:
        vesper init
        vesper doctor
        vesper start
        docker run --rm alpine:3.22 true

      Optional background service:
        vesper install
        vesper uninstall
    EOS
  end

  test do
    assert_match "Lifecycle CLI for Vesper", shell_output("#{bin}/vesper --help")
    assert_predicate libexec/"vesper-vmlauncher", :executable?
  end
end
