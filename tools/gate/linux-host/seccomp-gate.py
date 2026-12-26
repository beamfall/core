#!/usr/bin/env python3
"""seccomp-gate.py MOBY_DEFAULT_JSON OUT_JSON — the gate container's seccomp profile (CORE-4852).

Docker's default seccomp profile lets the namespace syscalls through only to a
process holding CAP_SYS_ADMIN, so bubblewrap, the Linux integration-worker
sandbox (internal/integrationhost/sandbox_linux.go), cannot create its user
namespace in the gate container. This script copies Docker's default profile
unchanged and appends one rule that allows exactly the syscalls bwrap needs to
build its sandbox, for every process and without a capability. The container
still runs without CAP_SYS_ADMIN, so these calls act only inside a user
namespace the gate user owns.

Seccomp stays on: everything else Docker's default blocks stays blocked.

The input is moby's profiles/seccomp/default.json at the tag pinned in
seccomp.env (SECCOMP_MOBY_TAG, SECCOMP_MOBY_SHA256); provision.sh checks its
sha256 before running this. README.md says how to refresh it.
"""

import json
import sys

# What bubblewrap calls to set up --unshare-all with its bind mounts. clone
# carries namespace flags, which Docker's default filters by argument; clone3
# is refused with ENOSYS there, so libc falls back to clone.
BWRAP_SYSCALLS = ["clone", "mount", "pivot_root", "setns", "umount2", "unshare"]


def main(argv):
    if len(argv) != 3:
        sys.exit("usage: seccomp-gate.py MOBY_DEFAULT_JSON OUT_JSON")
    with open(argv[1], encoding="utf-8") as src:
        profile = json.load(src)
    if profile.get("defaultAction") != "SCMP_ACT_ERRNO" or not isinstance(profile.get("syscalls"), list):
        sys.exit("seccomp-gate.py: input is not Docker's default profile (expected defaultAction SCMP_ACT_ERRNO)")
    profile["syscalls"].append({
        "names": BWRAP_SYSCALLS,
        "action": "SCMP_ACT_ALLOW",
        "comment": "CORE-4852: bubblewrap worker sandbox in the gate container",
    })
    with open(argv[2], "w", encoding="utf-8") as out:
        json.dump(profile, out, indent="\t", sort_keys=False)
        out.write("\n")


if __name__ == "__main__":
    main(sys.argv)
