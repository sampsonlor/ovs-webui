package runtimehost

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// OVSDBProcessIdentity converts private OVSDB monitor boot/peer evidence to
// the same opaque boot, PID and start-ticks identity as the native observer.
// A recorded identity still requires the caller to evaluate freshness.
func OVSDBProcessIdentity(bootID, peer string) string {
	pid, ticks, found := strings.Cut(peer, ":")
	if !found {
		return ""
	}
	pidNumber, pidErr := strconv.ParseUint(pid, 10, 31)
	startTicks, tickErr := strconv.ParseUint(ticks, 10, 64)
	if pidErr != nil || pidNumber == 0 || strconv.FormatUint(pidNumber, 10) != pid ||
		tickErr != nil || startTicks == 0 || strconv.FormatUint(startTicks, 10) != ticks {
		return ""
	}
	return ovsBootProcessIdentity(bootID, pid, ticks)
}

func ovsBootProcessIdentity(bootID, pid, ticks string) string {
	if len(bootID) != 36 || bootID[8] != '-' || bootID[13] != '-' || bootID[18] != '-' || bootID[23] != '-' {
		return ""
	}
	bootHex := strings.ReplaceAll(bootID, "-", "")
	if len(bootHex) != 32 || strings.Trim(bootHex, "0123456789abcdef") != "" {
		return ""
	}
	sum := sha256.Sum256([]byte(bootID + "/" + pid + "/" + ticks))
	return hex.EncodeToString(sum[:])
}
