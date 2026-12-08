#!/usr/bin/env bash
set -euo pipefail

if [[ "${GITHUB_ACTIONS:-}" != true || "${RUNNER_ENVIRONMENT:-}" != github-hosted ||
      "${OVS_FLOW_SLOT_QUALIFICATION:-}" != 1 || "${OVS_WITNESS_VERSION:-}" != 3.3.9 ]]; then
  echo 'OVS 3.3.9 flow-slot qualification requires an opted-in hosted runner' >&2
  exit 1
fi
case "${EXPECTED_MACHINE:?}" in x86_64|aarch64) ;; *) exit 1 ;; esac
test "$(uname -m)" = "$EXPECTED_MACHINE"

test "$(git rev-parse HEAD)" = "${FIXTURE_REVISION:?missing selected GitHub revision}"

repo="$(pwd -P)"
extension="$repo/extensions/ovs-witness/3.3.9"
report="$repo/test-results/openflow-slot"
mkdir -p "$repo/outputs" "$report"
out="$(mktemp -d "$repo/outputs/ovs-flow-slot-ci.XXXXXXXX")"
source="$out/source"
archive="$out/upstream.tar.gz"
proto_patch="$extension/flow-slot.patch"
context_patch="$extension/flow-authority-epoch.patch"
upstream='1a3fefbcd0b0f70ced621b92e286fef3dffaac09'
archive_digest='64e2d425eb34cafc405b641ca6ecacf2453ee37b9aa50b4b17dfb88aa9e7a52e'
patch_digest='08f8519d006752f1f30de25fe1a9d87e0f81844922fa6c02b668bbae170e2451'
context_digest='13044f4b854045a19698f62a583e5629554b0e3e45fc484b954ea1b7ba9d1fb1'

printf '%s  %s\n' "$patch_digest" "$proto_patch" | sha256sum --check --status
printf '%s  %s\n' "$context_digest" "$context_patch" | sha256sum --check --status
curl --fail --location --retry 0 --max-time 90 \
  "https://api.github.com/repos/openvswitch/ovs/tarball/$upstream" -o "$archive"
printf '%s  %s\n' "$archive_digest" "$archive" | sha256sum --check --status
mkdir "$source"
tar -xzf "$archive" --strip-components=1 -C "$source"
python3 "$extension/apply.py" "$source" "$archive"
python3 tests/ovs_witness/check_registry.py "$source"
python3 extensions/ovs-mirror-delete/apply.py 3.3.9 "$source" "$archive" --with-witness
python3 extensions/ovs-witness/apply_fdb.py 3.3.9 "$source"
(
  export GIT_CEILING_DIRECTORIES="$out"
  cd "$source"
  git apply --check --whitespace=error-all "$proto_patch"
  git apply --whitespace=error-all "$proto_patch"
  git apply --check --whitespace=error-all "$context_patch"
  git apply --whitespace=error-all "$context_patch"
  sha256sum configure.ac lib/ovs-webui-witness.h ofproto/ofproto.c \
    ofproto/connmgr.c ofproto/connmgr.h vswitchd/bridge.c \
    vswitchd/ovs-webui-flow-slot.inc vswitchd/vswitch.ovsschema \
    > "$report/patched-inputs.sha256"
  ./boot.sh > "$report/bootstrap.log" 2>&1
)
printf 'repository_commit=%s\novs_commit=%s\narchive_sha256=%s\nslot_patch_sha256=%s\ncontext_patch_sha256=%s\n' \
  "$(git rev-parse HEAD)" "$upstream" "$archive_digest" "$patch_digest" "$context_digest" > "$report/source.txt"

# Both variants are lab builds of the standard witness+Mirror+FDB baseline.
# Only the qualified variant enables the separate flow-slot command.
for mode in control qualified; do
  mkdir "$out/$mode"
  (
    cd "$out/$mode"
    flags=()
    if [ "$mode" = qualified ]; then
      flags+=(--enable-ovs-webui-flow-witness)
    fi
    "$source/configure" --enable-ssl --disable-libcapng --disable-shared --enable-static \
      --enable-ovs-webui-witness --enable-ovs-webui-mirror-fix "${flags[@]}" \
      --prefix="$out/install-$mode" CFLAGS='-O1 -g -Werror' LIBS='-lm' \
      > "$report/configure-$mode.log" 2>&1
    make -j4 > "$report/build-$mode.log" 2>&1
  )
done

# Kernel module loading is limited to the disposable GitHub-hosted VM.
sudo -- modprobe openvswitch
for mode in control qualified; do
  sudo -- env GITHUB_ACTIONS="$GITHUB_ACTIONS" RUNNER_ENVIRONMENT="$RUNNER_ENVIRONMENT" \
    OVS_FLOW_SLOT_QUALIFICATION=1 OVS_WITNESS_VERSION=3.3.9 \
    unshare --net -- python3 "$repo/tests/ovs_witness/flow_slot_native.py" \
      --build "$out/$mode" --source "$source" --mode "$mode" \
      --machine "$EXPECTED_MACHINE" --report "$report/native-$mode.json"
done

sudo -- env GITHUB_ACTIONS="$GITHUB_ACTIONS" RUNNER_ENVIRONMENT="$RUNNER_ENVIRONMENT" \
  OVS_FLOW_SLOT_QUALIFICATION=1 OVS_WITNESS_VERSION=3.3.9 \
  unshare --net -- python3 "$repo/tests/ovs_witness/flow_authority_native.py" \
  --build "$out/qualified" --source "$source" --machine "$EXPECTED_MACHINE" \
  --report "$report/native-connection-context.json"

# Build the optional CAS only after read-only qualification and explicit dispatch.
if [[ "${OVS_FLOW_CAS_QUALIFICATION:-}" == 1 ]]; then
  test "${GITHUB_EVENT_NAME:-}" = workflow_dispatch
  (cd "$repo/tests/ovs_witness" && python3 -B -m unittest test_flow_cas_recovery)
  cas_patch="$extension/lab-flow-cas.patch"
  fence_patch="$extension/lab-flow-cas-fixture-fence.patch"
  receipt_patch="$extension/lab-flow-cas-receipt.patch"
  fence_digest='315b1724ebf3699a767f178c980c1eb2379a9386e405c30d01e2cdb21209934c'
  cas_digest='ca2d5e6c0a3624714d16ddc8286018692aede0bbd673d37b75c1d7098725699e'
  receipt_digest='92c6d8e1e86bd9b8f6b21392aae7bd388c06e8fa012899d66010b88388d4d694'
  cas_source="$out/cas-source"
  cas_build="$out/cas"
  printf '%s  %s\n' "$cas_digest" "$cas_patch" | sha256sum --check --status
  printf '%s  %s\n' "$fence_digest" "$fence_patch" | sha256sum --check --status
  printf '%s  %s\n' "$receipt_digest" "$receipt_patch" | sha256sum --check --status
  printf 'lab_cas_patch_sha256=%s\nlab_cas_fixture_fence_sha256=%s\nlab_cas_receipt_sha256=%s\n' \
    "$cas_digest" "$fence_digest" "$receipt_digest" >> "$report/source.txt"
  cp -a "$source" "$cas_source"
  mkdir "$cas_build"
  (
    export GIT_CEILING_DIRECTORIES="$out"
    cd "$cas_source"
    git apply --check --whitespace=error-all "$cas_patch"
    git apply --whitespace=error-all "$cas_patch"
    git apply --check --whitespace=error-all "$fence_patch"
    git apply --whitespace=error-all "$fence_patch"
    git apply --check --whitespace=error-all "$receipt_patch"
    git apply --whitespace=error-all "$receipt_patch"
    sha256sum lib/ovs-webui-witness.h ofproto/ofproto.c vswitchd/bridge.c \
      vswitchd/ovs-webui-flow-slot.inc \
      > "$report/lab-cas-inputs.sha256"
  )
  (
    cd "$cas_build"
    "$cas_source/configure" --enable-ssl --disable-libcapng --disable-shared --enable-static \
      --enable-ovs-webui-witness --enable-ovs-webui-mirror-fix --enable-ovs-webui-flow-witness \
      --prefix="$out/install-cas" CFLAGS='-O1 -g -Werror' LIBS='-lm' \
      CPPFLAGS='-DENABLE_OVS_WEBUI_LAB_FLOW_CAS=1' > "$report/configure-cas.log" 2>&1
    make -j4 > "$report/build-cas.log" 2>&1
  )
  for mode in read-only cas; do
    build="$cas_build"
    fixture_source="$cas_source"
    if [[ "$mode" == read-only ]]; then
      build="$out/qualified"
      fixture_source="$source"
    fi
    sudo -- env GITHUB_ACTIONS="$GITHUB_ACTIONS" RUNNER_ENVIRONMENT="$RUNNER_ENVIRONMENT" \
      GITHUB_EVENT_NAME="$GITHUB_EVENT_NAME" OVS_FLOW_SLOT_QUALIFICATION=1 \
      OVS_FLOW_CAS_QUALIFICATION=1 OVS_WITNESS_VERSION=3.3.9 \
      unshare --net -- python3 "$repo/tests/ovs_witness/flow_cas_native.py" \
      --build "$build" --source "$fixture_source" --mode "$mode" \
      --machine "$EXPECTED_MACHINE" --report "$report/native-flow-cas-$mode.json"
  done
fi
