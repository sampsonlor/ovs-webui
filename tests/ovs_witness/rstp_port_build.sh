#!/usr/bin/env bash
set -euo pipefail

if [[ "${GITHUB_ACTIONS:-}" != true || "${RUNNER_ENVIRONMENT:-}" != github-hosted ||
      "${OVS_RSTP_PORT_QUALIFICATION:-}" != 1 ]]; then
  echo 'RSTP Port qualification requires an opted-in disposable GitHub-hosted runner' >&2
  exit 1
fi
case "${GITHUB_EVENT_NAME:-}" in workflow_dispatch|pull_request) ;; *) exit 1 ;; esac
case "${EXPECTED_MACHINE:?}" in x86_64|aarch64) ;; *) exit 1 ;; esac
test "$(uname -m)" = "$EXPECTED_MACHINE"
test "$(git rev-parse HEAD)" = "${FIXTURE_REVISION:?missing selected revision}"
export OVS_WITNESS_VERSION=3.3.9

repo="$(pwd -P)"
extension="$repo/extensions/ovs-witness/3.3.9"
tests="$repo/tests/ovs_witness"
report="$repo/test-results/rstp-port-qualification"
mkdir -p "$repo/outputs" "$report"
out="$(mktemp -d "$repo/outputs/ovs-rstp-port-ci.XXXXXXXX")"
baseline="$out/baseline-source"
patched="$out/patched-source"
archive="$out/upstream.tar.gz"
patch="$extension/rstp-port-witness-3.3.9.patch"
patch_digest='e57e60ff6b8c8a7c242f2132881d83b8facb7b722b221461ce0128a0c9bf6a17'
export GIT_CEILING_DIRECTORIES="$out"

stage=source-pins
status() {
  printf '{"stage":"%s","result":"%s"}\n' "$stage" "$1" > "$report/status.json.tmp"
  mv "$report/status.json.tmp" "$report/status.json"
}
trap 'status failed; printf "RSTP Port qualification failed at %s\n" "$stage" >&2' ERR
status started
read -r upstream archive_digest < <(python3 -I -B - "$extension/upstream.json" <<'PY'
import json, re, sys
from pathlib import Path

pin = json.loads(Path(sys.argv[1]).read_text(encoding="utf-8"))
assert pin["version"] == "3.3.9"
assert re.fullmatch("[a-f0-9]{40}", pin["commit"])
assert re.fullmatch("[a-f0-9]{64}", pin["archive_sha256"])
print(pin["commit"], pin["archive_sha256"])
PY
)
printf '%s  %s\n' "$patch_digest" "$patch" | sha256sum --check --status

stage=upstream-source
status started
curl --fail --location --retry 0 --max-time 90 \
  "https://api.github.com/repos/openvswitch/ovs/tarball/$upstream" -o "$archive"
printf '%s  %s\n' "$archive_digest" "$archive" | sha256sum --check --status
mkdir "$baseline"
tar -xzf "$archive" --strip-components=1 -C "$baseline"
python3 -I -B "$extension/apply.py" "$baseline" "$archive"
python3 -B "$tests/check_registry.py" "$baseline"
cp -a "$baseline" "$patched"
python3 -I -B "$extension/apply-rstp-port-witness-3.3.9.py" --apply "$patched" "$archive"

stage=portable-contract
status started
(cd "$tests" && python3 -B -m unittest -v test_qualify_stp_port_runtime test_rstp_port_recovery test_owned_vport_attach_probe)
CGO_ENABLED=0 go build -trimpath -o "$out/decoder" ./tests/ovs_witness/decoder

for source in "$baseline" "$patched"; do
  stage="bootstrap-$(basename "$source")"
  status started
  (cd "$source" && ./boot.sh) > "$out/$stage.log" 2>&1
done

for mode in baseline default legacy enabled sanitized; do
  source="$patched"
  flags=()
  cflags='-O1 -g -Werror'
  ldflags=''
  if [ "$mode" = baseline ]; then source="$baseline"; fi
  if [ "$mode" != default ]; then flags+=(--enable-ovs-webui-witness); fi
  if [[ "$mode" = enabled || "$mode" = sanitized ]]; then
    flags+=(--enable-ovs-webui-stp-port-witness)
  fi
  if [ "$mode" = sanitized ]; then
    flags+=(--enable-ovs-webui-stp-port-witness-diagnostics --enable-ovs-webui-owned-vport-diagnostics)
    cflags+=' -fsanitize=address,undefined -fno-omit-frame-pointer'
    ldflags='-fsanitize=address,undefined'
  fi

  stage="configure-$mode"
  status started
  mkdir "$out/$mode"
  (
    cd "$out/$mode"
    "$source/configure" --enable-ssl --disable-libcapng --disable-shared --enable-static \
      "${flags[@]}" CFLAGS="$cflags" LDFLAGS="$ldflags" LIBS='-lm'
  ) > "$out/$stage.log" 2>&1
  stage="compile-$mode"
  status started
  make -C "$out/$mode" -j4 > "$out/$stage.log" 2>&1
done

for mode in baseline enabled; do
  stage="upstream-rstp-$mode"
  status started
  make -C "$out/$mode" -j4 check TESTSUITEFLAGS="-k rstp" > "$out/$stage.log" 2>&1
done

stage=build-provenance
status started
manifest="$report/build-manifest.json"
python3 -I -B "$tests/rstp_port_manifest.py" "$out" "$extension" "$patch_digest" "$manifest"
manifest_digest="$(sha256sum "$manifest" | cut -d ' ' -f 1)"

stage=kernel-datapath
status started
sudo -- modprobe openvswitch
stage=native-owned-vport-attach
status started
owned_attach_failed=0
if ! sudo -- env \
  ASAN_OPTIONS=detect_leaks=0:abort_on_error=1 UBSAN_OPTIONS=halt_on_error=1:print_stacktrace=1 \
  unshare --net -- python3 -I -B "$tests/owned_vport_attach_probe.py" \
  --disposable-vm --repo "$repo" --source "$patched" --build "$out/sanitized" \
  --manifest "$manifest" --manifest-sha256 "$manifest_digest" --decoder "$out/decoder" \
  --build-commit "$FIXTURE_REVISION" --report "$report/$stage.json" > "$out/$stage.log" 2>&1; then
  owned_attach_failed=1
fi
recovery_failure_stage=
for family in ipv4 ipv6; do
  stage="native-explicit-recovery-$family"
  status started
  if ! sudo -- env \
    ASAN_OPTIONS=detect_leaks=0:abort_on_error=1 UBSAN_OPTIONS=halt_on_error=1:print_stacktrace=1 \
    unshare --net -- python3 -I -B "$tests/rstp_port_recovery_native.py" \
    --disposable-vm --family "$family" --repo "$repo" --source "$patched" --build "$out/sanitized" \
    --manifest "$manifest" --manifest-sha256 "$manifest_digest" --decoder "$out/decoder" \
    --build-commit "$FIXTURE_REVISION" --report "$report/$stage.json" > "$out/$stage.log" 2>&1; then
    recovery_failure_stage="$stage"
  fi
done
for mode in baseline default legacy enabled sanitized; do
  stage="native-$mode"
  status started
  source="$patched"
  case "$mode" in
    baseline) source="$baseline"; probe=v1-gap ;;
    default) probe=default-denial ;;
    legacy) probe=legacy-only ;;
    enabled|sanitized) probe=port-witness ;;
  esac
  if ! sudo -- env GITHUB_ACTIONS="$GITHUB_ACTIONS" RUNNER_ENVIRONMENT="$RUNNER_ENVIRONMENT" \
    GITHUB_EVENT_NAME="$GITHUB_EVENT_NAME" OVS_RSTP_PORT_QUALIFICATION=1 \
    ASAN_OPTIONS=detect_leaks=0:abort_on_error=1 UBSAN_OPTIONS=halt_on_error=1:print_stacktrace=1 \
    unshare --net -- python3 -I -B "$tests/qualify_stp_port_runtime.py" \
    --repo "$repo" --source "$source" --build "$out/$mode" --mode "$probe" --variant "$mode" \
    --build-commit "$FIXTURE_REVISION" --version 3.3.9 --decoder "$out/decoder" \
    --manifest "$manifest" --manifest-sha256 "$manifest_digest" \
    --report "$report/$stage.json" > "$out/$stage.log" 2>&1; then
    if [[ "$mode" = sanitized && -f "$report/$stage.json" ]]; then
      python3 -I -B -c 'import json, sys; print(json.dumps(json.load(open(sys.argv[1]))["failure"]))' "$report/$stage.json"
    fi
    false
  fi
done
if [[ "$owned_attach_failed" != 0 ]]; then
  stage=native-owned-vport-attach
  false
fi
if [[ -n "$recovery_failure_stage" ]]; then
  stage="$recovery_failure_stage"
  false
fi
stage=completed
status passed
