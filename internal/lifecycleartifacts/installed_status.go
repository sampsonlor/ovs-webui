package lifecycleartifacts

import (
	"bufio"
	"bytes"
	"context"
	"strings"

	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
)

// readInstalledStatus checks only the three packages in the reviewed Noble
// transition. A parse failure cannot establish absence or a settled state.
func readInstalledStatus(ctx context.Context, raw []byte, arch, release string) lifecycle.ProofState {
	if len(raw) == 0 || bytes.IndexByte(raw, 0) >= 0 {
		return lifecycle.ProofUnknown
	}

	fields := make(map[string]string, 4)
	seen := make(map[string]bool, 3)
	contradiction := false
	haveHeader := false
	lastObserved := false

	finish := func() bool {
		if !haveHeader {
			return true
		}
		name := fields["Package"]
		if name == "" {
			return false
		}
		switch name {
		case "openvswitch-common", "openvswitch-switch", "python3-openvswitch":
			archField, version, status := fields["Architecture"], fields["Version"], fields["Status"]
			if seen[name] || archField == "" || version == "" || status == "" {
				return false
			}
			seen[name] = true
			contradiction = contradiction || archField != arch || version != release || status != "install ok installed"
		}
		clear(fields)
		haveHeader, lastObserved = false, false
		return true
	}

	input := bufio.NewScanner(bytes.NewReader(raw))
	for input.Scan() {
		if ctx.Err() != nil {
			return lifecycle.ProofUnknown
		}
		line := input.Text()
		if line == "" {
			if !finish() {
				return lifecycle.ProofUnknown
			}
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			if !haveHeader || lastObserved {
				return lifecycle.ProofUnknown
			}
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok || key == "" || strings.ContainsAny(key, " \t") {
			return lifecycle.ProofUnknown
		}
		haveHeader = true
		lastObserved = false
		switch strings.ToLower(key) {
		case "package":
			key = "Package"
		case "architecture":
			key = "Architecture"
		case "version":
			key = "Version"
		case "status":
			key = "Status"
		default:
			continue
		}
		if _, exists := fields[key]; exists {
			return lifecycle.ProofUnknown
		}
		fields[key] = strings.Trim(value, " \t")
		lastObserved = true
	}
	if input.Err() != nil || ctx.Err() != nil || !finish() {
		return lifecycle.ProofUnknown
	}
	if contradiction {
		return lifecycle.ProofContradicted
	}
	if len(seen) != 3 {
		return lifecycle.ProofMissing
	}
	return lifecycle.ProofVerified
}
