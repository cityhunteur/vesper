---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-26
---

# Security

Trust boundaries, host exposure rules, macOS entitlements and Seatbelt sandboxes, and concrete threat analysis for Vesper.

| Page | Purpose |
|---|---|
| [Security model](security-model.md) | Trust boundaries, host exposure rules, security-sensitive changes, required checks, and review rules |
| [Threat model](threat-model.md) | Structured threat fact tables and subsystem-by-subsystem security controls across ports, shares, confinement, and microVMs |
| [Entitlements and sandbox](entitlements-and-sandbox.md) | macOS entitlement plists and deny-by-default Seatbelt profiles (`ADR 0012`) |
| [Pre-GA security review](pre-ga-security-review.md) | Pre-GA threat-model and Firecracker containment audit (`TD-051`), verified against live suites and formal proofs |
