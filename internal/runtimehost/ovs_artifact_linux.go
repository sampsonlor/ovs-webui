//go:build linux

package runtimehost

import (
	"context"
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

var errOVSArtifact = errors.New("reviewed OVS artifact unavailable")

// ApprovedOVSArtifact records the identity of one root-owned file whose exact
// size and digest have been verified. Its path is private deployment input.
type ApprovedOVSArtifact struct {
	path string
	stat unix.Stat_t
}

// VerifyOVSArtifact validates package bytes outside the advisory request path.
// A small schema can also be returned to compute its canonical inventory hash.
func VerifyOVSArtifact(ctx context.Context, path string, size int64, pin string, schema bool) (ApprovedOVSArtifact, []byte, error) {
	var empty ApprovedOVSArtifact
	if size <= 0 || size > 32<<20 || schema && size > 512<<10 || !ovsDigest(pin) || !validOVSLinuxPath(path, 4095) {
		return empty, nil, errOVSArtifact
	}
	resolved, before, err := ovsPathIdentity(path, 0)
	if err != nil || resolved != path || !ovsTrustedRegular(before, 0, size) || before.Size != size || before.Nlink != 1 {
		return empty, nil, errOVSArtifact
	}
	fd, err := unix.Open(resolved, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return empty, nil, errOVSArtifact
	}
	file := os.NewFile(uintptr(fd), "reviewed-ovs-artifact")
	defer file.Close()
	var held unix.Stat_t
	if unix.Fstat(fd, &held) != nil || held.Nlink != 1 || !ovsSameFile(before, held) {
		return empty, nil, errOVSArtifact
	}
	var data []byte
	var output *[]byte
	if schema {
		data = make([]byte, 0, size)
		output = &data
	}
	actual, ok := ovsFileDigest(ctx, file, before, size, output)
	artifact := ApprovedOVSArtifact{path: path, stat: before}
	if !ok || actual != pin || !artifact.Current(ctx) {
		return empty, nil, errOVSArtifact
	}
	return artifact, data, nil
}

func (a ApprovedOVSArtifact) Current(ctx context.Context) bool {
	if a.path == "" || ctx.Err() != nil {
		return false
	}
	path, current, err := ovsPathIdentity(a.path, 0)
	return err == nil && path == a.path && current.Nlink == 1 && ovsSameFile(a.stat, current)
}
