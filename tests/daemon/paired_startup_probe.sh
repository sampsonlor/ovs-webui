#!/bin/bash
set -Eeuo pipefail
stage=runner-and-namespace
trap 'printf "paired startup fixture failed at %s\n" "$stage" >&2' ERR

test "$#" -eq 3
test "${GITHUB_ACTIONS:-}" = true
test "${RUNNER_ENVIRONMENT:-}" = github-hosted
test "$(id -u)" -eq 0
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
test "$(readlink /proc/self/ns/net)" != "$(readlink /proc/1/ns/net)"

binary_dir=$1
web_uid=$2
web_gid=$3
stage=reviewed-daemon-binaries
[[ "$binary_dir" = /* && "$web_uid" =~ ^[1-9][0-9]*$ && "$web_gid" =~ ^[1-9][0-9]*$ ]]
test -x "$binary_dir/ovs-mgrd"
test -x "$binary_dir/ovs-webd"

# The private mount and network namespaces were checked before creating
# the canonical names. Both exist only for the lifetime of this fixture.
stage=private-state-mount
mount -t tmpfs -o nodev,nosuid,noexec,mode=0755,size=32m paired-restore-fixture /var/lib
test "$(findmnt --noheadings --output SOURCE,FSTYPE --mountpoint /var/lib | xargs)" = 'paired-restore-fixture tmpfs'
state=/var/lib/ovs-webui
install -d -m 0755 "$state"
install -d -m 0700 "$state/manager"
install -d -m 0700 -o "$web_uid" -g "$web_gid" "$state/web"
umask 077
marker="$state/restore-install.pending"
printf '%s\n' isolated-paired-restore-fixture > "$marker"
initial=$(sha256sum "$marker" | cut -d ' ' -f 1)

require_blocked() {
  local service=$1 result code=0
  shift
  result=$(timeout --kill-after=1s 8s "$@" 2>&1) || code=$?
  if test "$code" -ne 1; then
    printf '%s did not stop at the paired restore startup gate (status %s)\n' "$service" "$code" >&2
    return 1
  fi
  printf '%s\n' "$result" | jq -e -s --arg service "$service" '
    length == 1 and .[0].service == $service and
    .[0].msg == "paired_restore_startup_blocked" and .[0].code == "RESTORE_INSTALL_PENDING"
  ' >/dev/null
}

stage=manager-refusal
require_blocked ovs-mgrd "$binary_dir/ovs-mgrd" --database="$state/manager/manager.db" \
  --webd-uid="$web_uid" --webd-gid="$web_gid" --socket=/var/lib/fixture-mgrd.sock
stage=web-refusal
require_blocked ovs-webd setpriv --reuid "$web_uid" --regid "$web_gid" --clear-groups -- \
  "$binary_dir/ovs-webd" --database="$state/web/web.db"

# A pending restore must block both binaries before any database or lock is opened.
stage=preserved-marker-and-state
test "$(find /var/lib -mindepth 1 -printf '%P\n' | LC_ALL=C sort)" = "$(printf '%s\n' \
  ovs-webui ovs-webui/manager ovs-webui/restore-install.pending ovs-webui/web)"
test "$initial" = "$(sha256sum "$marker" | cut -d ' ' -f 1)"
jq -n '{
  scope: "isolated-canonical-paired-restore-startup",
  mount_namespace_distinct: true,
  network_namespace_distinct: true,
  original_pending_marker_preserved: true,
  database_or_process_lock_created: false,
  services: {"ovs-mgrd": "RESTORE_INSTALL_PENDING", "ovs-webd": "RESTORE_INSTALL_PENDING"}
}'
