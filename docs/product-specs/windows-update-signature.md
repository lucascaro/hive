---
issue: null
title: "Authenticate Windows updates, not just checksum them"
type: bug
complexity: M
priority: P1
stage: PLAN
---

# Authenticate Windows updates, not just checksum them

- **Issue:** —
- **Type:** bug
- **Complexity:** M
- **Priority:** P1
- **Roadmap:** [expert-review-roadmap](../exec-plans/active/expert-review-roadmap.md)

## Problem
The macOS updater pins the Team ID and runs `codesign --strict -R` and `spctl` before swapping. The Windows updater (`cmd/hivegui/update_apply_windows.go` ~:78-130) checks only that the zip's SHA-256 matches `checksums.txt`, and that file comes from the **same** GitHub release. The code comment there already says so. Anyone who compromises the release (a maintainer account, a CI token, the workflow) gets code execution on every Windows user who updates.

## Desired behavior
Pick one in the plan:
- **(a) Detached signature.** Sign `checksums.txt` with an ed25519 key (minisign or Go's `crypto/ed25519`) whose public key is compiled into the GUI. The private key never reaches CI (see key custody below). The updater refuses a release whose signature is missing or invalid, and says so plainly.
- **(b) Authenticode.** Sign the Windows binaries, and have the updater verify the publisher before swapping. Needs a certificate, which costs money and needs provisioning.

The recommendation is (a): no certificate cost, works the same for all platforms, and can be added for Linux later.

**Key custody is the whole point.** If the signing key is a CI secret readable by the release workflow, a compromised workflow can sign a malicious manifest, which defeats (a). The signing step must sit outside the workflow's control: the maintainer signs `checksums.txt` locally (or with a hardware key) after CI uploads the artifacts, and the release is published only once the signature is attached. The plan must state who holds the key and how it is rotated.

## Success criteria
1. A tampered `checksums.txt`, a missing `.sig`, or a signature from the wrong key each makes the update refuse with a clear message. Tested.
2. `scripts/release-artifacts.sh` produces the signature in CI. Release docs list the new secret.
3. Key rotation plan documented: support two embedded keys during a rotation.

## Open questions
Key custody and rotation are the user's decision. The first signed release must ship before any release relies on it.
