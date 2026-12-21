# Pre-release Homebrew formula template for Vesper (TD-046).
# Release tarball URL, sha256, and Apple Developer ID signing are populated when the owner cuts a tagged release.
class Vesper < Formula
  desc "Firecracker-compatible microVM control plane and isolated Docker runtime for Apple silicon"
  homepage "https://github.com/cityhunteur/vesper"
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
      Binaries installed from HEAD are ad-hoc signed with hardened runtime entitlements.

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
