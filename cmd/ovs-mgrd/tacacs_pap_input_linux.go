//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/sampsonlor/ovs-webui/internal/tacacstrustpreview"
	"golang.org/x/sys/unix"
)

// Passwords arrive as one bounded line on an anonymous pipe. The operator cannot pass
// the password through the argument list, an environment variable or a file.
func readTACACSTrialPassword(ctx context.Context, input *os.File) ([]byte, error) {
	if input == nil {
		return nil, tacacstrustpreview.PAPTrialInvalidInput
	}
	fd := int(input.Fd())
	var stat unix.Stat_t
	if unix.Fstat(fd, &stat) != nil || stat.Mode&unix.S_IFMT != unix.S_IFIFO {
		return nil, tacacstrustpreview.PAPTrialInvalidInput
	}
	target, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", fd))
	if err != nil || target != fmt.Sprintf("pipe:[%d]", stat.Ino) {
		return nil, tacacstrustpreview.PAPTrialInvalidInput
	}
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil || unix.SetNonblock(fd, true) != nil {
		return nil, tacacstrustpreview.PAPTrialInvalidInput
	}
	defer unix.FcntlInt(uintptr(fd), unix.F_SETFL, flags)

	var buffer [257]byte
	defer clear(buffer[:])
	poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	length := 0
	for length < len(buffer) {
		if ctx.Err() != nil {
			return nil, tacacstrustpreview.PAPTrialInvalidInput
		}
		n, err := unix.Poll(poll, 100)
		if errors.Is(err, unix.EINTR) || err == nil && n == 0 {
			continue
		}
		if err != nil || poll[0].Revents&(unix.POLLIN|unix.POLLHUP) == 0 {
			break
		}
		read, err := unix.Read(fd, buffer[length:])
		if errors.Is(err, unix.EINTR) || errors.Is(err, unix.EAGAIN) {
			continue
		}
		if err != nil {
			break
		}
		if read == 0 {
			if ctx.Err() == nil && length >= 2 && bytes.IndexByte(buffer[:length], '\n') == length-1 {
				return append([]byte(nil), buffer[:length-1]...), nil
			}
			break
		}
		length += read
	}
	return nil, tacacstrustpreview.PAPTrialInvalidInput
}
