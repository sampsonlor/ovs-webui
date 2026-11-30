package runtimecontrol

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestRestoreExclusionPinsLiteralPersistentMaskLink(t *testing.T) {
	path := t.TempDir()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	name := "ovs-webd.service"
	mask := filepath.Join(path, name)
	fd, uid := int(file.Fd()), uint32(os.Geteuid())
	for _, target := range []string{"../dev/null", "/run/systemd/system/" + name, "/etc/systemd/system/other.service"} {
		if err := os.Symlink(target, mask); err != nil {
			t.Fatal(err)
		}
		if _, ok := restoreMaskLink(fd, name, uid); ok {
			t.Fatalf("accepted a redirected mask: %s", target)
		}
		if err := os.Remove(mask); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(mask, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := restoreMaskLink(fd, name, uid); ok {
		t.Fatal("accepted an empty regular unit file")
	}
	writeMask := func() restoreFileProof {
		t.Helper()
		replacement := filepath.Join(path, "new-mask")
		if err := os.Symlink("/dev/null", replacement); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(replacement, mask); err != nil {
			t.Fatal(err)
		}
		proof, ok := restoreMaskLink(fd, name, uid)
		if !ok {
			t.Fatal("rejected an exact root-equivalent fixture mask")
		}
		return proof
	}
	first := writeMask()
	if latest := writeMask(); latest == first {
		t.Fatal("file witness obscured a replacement mask")
	}
	if _, ok := restoreMaskLink(fd, name, uid+1); ok {
		t.Fatal("accepted a mask with the wrong owner")
	}
}

func TestRestoreExclusionRefusesVolatileMaskFilesystems(t *testing.T) {
	if !durableMaskFilesystem(unix.EXT4_SUPER_MAGIC) || !durableMaskFilesystem(unix.XFS_SUPER_MAGIC) ||
		durableMaskFilesystem(unix.TMPFS_MAGIC) || durableMaskFilesystem(unix.OVERLAYFS_SUPER_MAGIC) {
		t.Fatal("unsupported or volatile mask filesystem was accepted")
	}
}

func TestRestoreExclusionUsesKernelNamespaceIdentity(t *testing.T) {
	namespace := unix.Stat_t{Dev: 4, Ino: 5, Ctim: unix.Timespec{Sec: 10}}
	priorNamespace := restoreNamespaceStamp(namespace)
	priorFile := restoreStamp(namespace)
	namespace.Ctim.Sec++
	if restoreNamespaceStamp(namespace) != priorNamespace || restoreStamp(namespace) == priorFile {
		t.Fatal("ephemeral nsfs timestamps must not affect namespace identity or weaken file identity")
	}
	namespace.Ino++
	if restoreNamespaceStamp(namespace) == priorNamespace {
		t.Fatal("a different namespace inode must change the witness")
	}
}
