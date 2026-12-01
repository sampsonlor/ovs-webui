//go:build linux

package linux

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"math"

	"golang.org/x/sys/unix"
)

type managementPathPolicy struct {
	state  string
	digest [sha256.Size]byte
}

func readManagementPathPolicy(ctx context.Context, socket *neighborRoute) managementPathPolicy {
	result := managementPathPolicy{state: "default-only"}
	hash := sha256.New()
	for _, family := range []byte{unix.AF_INET, unix.AF_INET6} {
		count, defaultMask := 0, uint8(0)
		err := socket.dump(ctx, unix.RTM_GETRULE, family, func(data []byte) error {
			count++
			if count > 128 || len(data) < 12 || data[0] != family {
				return errManagementPathWire
			}
			_, _ = hash.Write(binary.NativeEndian.AppendUint32(nil, uint32(len(data))))
			_, _ = hash.Write(data)
			bit := managementDefaultRule(data, family)
			if bit == 0 || defaultMask&bit != 0 {
				result.state = "additional-or-altered-rules"
			}
			defaultMask |= bit
			return nil
		})
		if err != nil {
			return managementPathPolicy{state: "unknown"}
		}
		expected := uint8(0b011)
		if family == unix.AF_INET {
			expected = 0b111
		}
		if defaultMask != expected {
			result.state = "additional-or-altered-rules"
		}
	}
	copy(result.digest[:], hash.Sum(nil))
	return result
}

func managementDefaultRule(data []byte, family byte) uint8 {
	// See fib_rule_hdr and FRA_* in Linux uapi/linux/fib_rules.h. The
	// ordinary kernel rules have no selectors or filtering flags.
	const (
		headerSize              = 12
		actionLookup            = 1
		priorityAttribute       = 6
		suppressPrefixAttribute = 14
		tableAttribute          = 15
		protocolAttribute       = 21
	)
	if len(data) < headerSize || data[0] != family || !bytes.Equal(data[1:4], []byte{0, 0, 0}) ||
		data[5] != 0 || data[6] != 0 || data[7] != actionLookup || binary.NativeEndian.Uint32(data[8:]) != 0 {
		return 0
	}
	attrs, err := genericAttributes(data[headerSize:])
	if err != nil {
		return 0
	}
	for key := range attrs {
		switch key {
		case priorityAttribute, suppressPrefixAttribute, tableAttribute, protocolAttribute:
		default:
			return 0
		}
	}
	priority, priOK := managementPathNumber(attrs, priorityAttribute)
	table, tabOK := managementPathNumber(attrs, tableAttribute)
	suppress, suppressOK := managementPathNumber(attrs, suppressPrefixAttribute)
	protocol := attrs[protocolAttribute]
	if !priOK || !tabOK || !table.Present || table.Value != uint32(data[4]) ||
		!suppressOK || !suppress.Present || suppress.Value != math.MaxUint32 ||
		!protocol.scalar(1) || protocol.data[0] != unix.RTPROT_KERNEL {
		return 0
	}
	switch {
	case table.Value == unix.RT_TABLE_LOCAL && priority.Value == 0:
		return 0b001
	case table.Value == unix.RT_TABLE_MAIN && priority.Value == 32766:
		return 0b010
	case family == unix.AF_INET && table.Value == unix.RT_TABLE_DEFAULT && priority.Value == 32767:
		return 0b100
	}
	return 0
}
