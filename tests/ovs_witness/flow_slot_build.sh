#!/usr/bin/env bash
set -euo pipefail

if [[ "${GITHUB_ACTIONS:-}" != true || "${RUNNER_ENVIRONMENT:-}" != github-hosted ||
      "${OVS_FLOW_SLOT_QUALIFICATION:-}" != 1 || "${OVS_WITNESS_VERSION:-}" != 3.3.9 ]]; then
  echo 'OVS 3.3.9 flow-slot qualification requires an opted-in hosted runner' >&2
  exit 1
fi
case "${EXPECTED_MACHINE:?}" in x86_64|aarch64) ;; *) exit 1 ;; esac
test "$(uname -m)" = "$EXPECTED_MACHINE"

repo="$(pwd -P)"
extension="$repo/extensions/ovs-witness/3.3.9"
report="$repo/test-results/openflow-slot"
mkdir -p "$repo/outputs" "$report"
out="$(mktemp -d "$repo/outputs/ovs-flow-slot-ci.XXXXXXXX")"
source="$out/source"
archive="$out/upstream.tar.gz"
proto_patch="$extension/flow-slot.patch"
upstream='1a3fefbcd0b0f70ced621b92e286fef3dffaac09'
archive_digest='64e2d425eb34cafc405b641ca6ecacf2453ee37b9aa50b4b17dfb88aa9e7a52e'
patch_digest='f9f01e71faace7eb26c39630e8e35f4a6f23cd904bd9c2e2df068fbceab6c93c'

printf '%s  %s\n' "$patch_digest" "$proto_patch" | sha256sum --check --status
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
  sha256sum configure.ac lib/ovs-webui-witness.h ofproto/ofproto.c \
    vswitchd/bridge.c vswitchd/ovs-webui-flow-slot.inc vswitchd/vswitch.ovsschema \
    > "$report/patched-inputs.sha256"
  ./boot.sh > "$report/bootstrap.log" 2>&1
)
printf 'repository_commit=%s\novs_commit=%s\narchive_sha256=%s\nslot_patch_sha256=%s\n' \
  "$(git rev-parse HEAD)" "$upstream" "$archive_digest" "$patch_digest" > "$report/source.txt"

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
