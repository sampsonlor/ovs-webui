# Isolated sysfs vport master link proof

Linux creates the local system vport's network-device master link during
attachment and removes it during detach. Its sysfs inode retains a reference
to the specific kernel filesystem node. The probe holds that node with
`O_PATH | O_NOFOLLOW` and independently opens the current link for comparison.
[Linux vport attach and detach](https://github.com/torvalds/linux/blob/v7.0/net/openvswitch/vport-netdev.c#L71-L168) ·
[Linux master sysfs link](https://github.com/torvalds/linux/blob/v7.0/net/core/dev.c#L8183-L8277) ·
[Linux kernfs node reference](https://github.com/torvalds/linux/blob/v7.0/fs/kernfs/inode.c#L188-L256)

The probe first creates a new network namespace and a separate mount namespace.
It makes the mount tree private inside that process and mounts a read-only
sysfs at its temporary path. It requires the new network view to contain
only loopback before it creates the synthetic devices, and unmounts its
temporary path at exit.

On one private down veth, the probe confirms the master points to the exact
synthetic datapath. It retains both the protocol-zero packet descriptor and
the master symlink descriptor, deletes the vport, and confirms the link has
disappeared while the descriptors survive. A second attachment has the same
vport tuple and underlying device. The new master symlink must have a
different inode while the old inode remains pinned.

```sh
sudo -- /usr/bin/python3 -I -B tests/ovs_witness/sysfs_vport_master_probe.py \
  --disposable-vm --report "$fresh_report"
```

The report qualifies continuity of an already sampled link in a private
fixture. Its initial sample follows the attachment. A second writer could
replace the vport before that initial sample, so the probe grants no daemon
ownership or Manager write authority.
