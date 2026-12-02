# Private ext4 writer-fence qualification

This optional native Noble phase follows a verified private reverse recovery. It works on the same authenticated second boot and binds the host-held reverse receipt, exact installed dpkg status, closed candidate data and exact privately recovered prior bytes. It checks those same sources after the test. The canonical OVSDB link, vendor units and system package state remain untouched by this phase.

## Fixture disk and trusted actors

The host creates one new 32 MiB zero-backed QEMU disk with the dedicated virtio serial. The guest action requires the existing authenticated boot and private mount/network namespaces. It verifies the exact whole virtio block device, serial and capacity, no partition or holder, no self or PID 1 mount alias, and every byte blank before formatting. It formats only that disposable disk. The newly mounted filesystem must present the pinned fixture UUID, ext4 type and private mount identity. The controller unmounts the disk on exit and the QEMU launcher discards it.

The trusted privileged actors are the QEMU host coordinator and the authenticated guest fixture guardian. A supervised same-UID peer deliberately exercises pathname replacement only in an independent negative control. Ordinary workers have UID and GID 65534, no supplementary groups, no capabilities, no inherited file handles beyond the pipes, and no-new-privileges. The positive test creates a parent owned and writable only by the trusted guardian's credentials, uses known test filenames and runs after the negative-control peers have exited.

## Native evidence

| Operation | Required result |
| --- | --- |
| Separate unprivileged process reads the candidate, attempts to open it writable and attempts to rename over it | Read succeeds and hashes to the expected file. Both write and rename are refused by the kernel. |
| Constrained open of a symlink under the held directory fd | `openat2` rejects the lookup. Its path resolution flags constrain lookup through all components and forbid a mount crossing. |
| Another process holds a writable file descriptor or retains a shared writable mapping after closing its original descriptor | Kernel refuses the controller's write-lease acquisition. No guarded publication takes place in either case. |
| Another process makes a nonblocking conflicting open after a write lease exists | The kernel denies or defers that open, delivers the lease-break notification and causes the fixture to reject publication. |
| Supervised same-UID peer renames a different inode with identical bytes over the inspected name | Rename can succeed while the old inode's local lease survives. The held descriptor and pathname identities diverge, so admission rejects the new name. |
| The same inode is modified, or the protected parent is moved and replaced | Name/content admission rejects the modified case. |
| A new recovered file is prepared with an occupied destination | `RENAME_NOREPLACE` returns `EEXIST`. The sole trusted guardian then uses the validated directory and file identities for one private replacement, syncs the recovered file and parent, and reopens the name to verify the recovered hash and inode. The old candidate descriptor and an independent sealed file still give the expected bytes. |

The named fixture contains the above effects. The production writer-fence and canonical publication fields deliberately remain false. The test does not claim that an ordinary write lease excludes pathname rebinding, that namespaces exclude an uncontrolled privileged process, or that a successful file and directory sync qualifies abrupt power-loss recovery. [Linux file lease behavior](https://man7.org/linux/man-pages/man2/F_SETLEASE.2const.html) · [Linux 6.8 rename implementation](https://github.com/torvalds/linux/blob/v6.8/fs/namei.c#L4591-L4602) · [Linux rename API](https://man7.org/linux/man-pages/man2/rename.2.html)

## Workflow and acceptance

The existing native Noble matrix accepts `validate_private_writer_fence=true` after the candidate, forward and reverse checks have qualified independently. Enabling it selects those prerequisites in the current run. The first install command and the default workflow remain unchanged. The command budget is 32 minutes in a 34-minute step, inside an 85-minute opt-in job. Native results or refusals go into `noble-<arch>-private-ext4-writer-fence`, separately from the forward and reverse reports. Later failures preserve previous valid reports.

Portable tests cover guard ordering, fresh block backing, identity mismatch, follow-up suppression on failed reverse, fixture proof validation and scoped error outcomes. Offline tests exercise source and media preparation only. Both real ext4 and credential/lease behaviors still require the hosted amd64 and arm64 guest runs.
