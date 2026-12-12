#!/usr/bin/env bash
# Non-vacuity controls for the ADR-0161 compat matrix validator: a good matrix and
# results pass, and each input that would let a release pass by omission is refused.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CHECK="$ROOT/script/compat-matrix-check.py"
MATRIX="$ROOT/docs/release/compat-matrix.json"
tmp="$(mktemp -d "${TMPDIR:-/tmp}/compat-matrix-test.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT

fail() { echo "compat-matrix-check_test: $*" >&2; exit 1; }
refuses() {
  local name="$1"; shift
  if python3 -I "$CHECK" "$@" >"$tmp/out" 2>&1; then
    cat "$tmp/out" >&2
    fail "accepted $name"
  fi
}

python3 -I "$CHECK" --matrix "$MATRIX" >/dev/null || fail "refused the committed matrix"

python3 -I - "$MATRIX" "$tmp" <<'PY'
import copy, json, sys
matrix = json.load(open(sys.argv[1]))
tmp = sys.argv[2]
good = {"devices": {}}
for d in matrix["devices"]:
    if d["tier"] == "blocking":
        good["devices"][d["id"]] = {"checks": {c: "pass" for c in matrix["smokeChecks"]}}
    else:
        good["devices"][d["id"]] = {"status": "pass"}
def put(name, doc):
    json.dump(doc, open(f"{tmp}/{name}.json", "w"))
put("good", good)

r = copy.deepcopy(good); r["devices"]["android-avd-tv"]["checks"]["seek"] = "fail"; put("failed-check", r)
r = copy.deepcopy(good); del r["devices"]["android-avd-tv"]["checks"]["hdr-path"]; put("missing-check", r)
r = copy.deepcopy(good); del r["devices"]["web-engines"]; put("missing-device", r)
r = copy.deepcopy(good); r["devices"]["ghost-tv"] = {"status": "pass"}; put("unknown-device", r)
r = copy.deepcopy(good); r["devices"]["roku-midrange"] = {"status": "waived"}; put("waiver-no-reason", r)
r = copy.deepcopy(good); r["devices"]["lg-panel"] = {"status": "skipped"}; put("bad-status", r)

m = copy.deepcopy(matrix); m["devices"] = [d for d in m["devices"] if d["tier"] != "blocking"]; put("m-no-blocking", m)
m = copy.deepcopy(matrix); m["devices"].append(dict(m["devices"][0])); put("m-duplicate", m)
m = copy.deepcopy(matrix); m["smokeChecks"] = m["smokeChecks"][:-1]; put("m-short-smoke", m)
m = copy.deepcopy(matrix); m["adr"] = "0001"; put("m-wrong-adr", m)

w = copy.deepcopy(good); w["devices"]["roku-midrange"] = {"status": "waived", "reason": "hardware not purchased (TVC-1)"}; put("waived-ok", w)
PY

python3 -I "$CHECK" --matrix "$MATRIX" --results "$tmp/good.json" >/dev/null || fail "refused good results"
python3 -I "$CHECK" --matrix "$MATRIX" --results "$tmp/waived-ok.json" >/dev/null || fail "refused a reasoned waiver"
for c in failed-check missing-check missing-device unknown-device waiver-no-reason bad-status; do
  refuses "results $c" --matrix "$MATRIX" --results "$tmp/$c.json"
done
for c in m-no-blocking m-duplicate m-short-smoke m-wrong-adr; do
  refuses "matrix $c" --matrix "$tmp/$c.json"
done
refuses "missing matrix file" --matrix "$tmp/nope.json"
refuses "missing results file" --matrix "$MATRIX" --results "$tmp/nope.json"
echo "compat-matrix-check_test: ok"
