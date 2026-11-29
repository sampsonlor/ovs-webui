package linux

import (
	"bytes"
	"encoding/binary"
	"errors"
)

// These Linux UAPI wire values are kept independent of GOOS so that the
// admission parser and its malformed-message cases run on every development OS.
// Layouts: linux/{if_addr,rtnetlink,fib_rules}.h. No row can authorize a write.
var (
	errOfflineDependency = errors.New("host network dependency requires reviewed migration")
	errOfflineUnproven   = errors.New("host network dependency observation unproven")
)

type offlineAttribute struct {
	flags uint16
	value []byte
}

func offlineAttributes(data []byte) (map[uint16]offlineAttribute, error) {
	attrs := map[uint16]offlineAttribute{}
	for len(data) > 0 {
		if len(data) < 4 {
			return nil, errOfflineUnproven
		}
		n := int(binary.NativeEndian.Uint16(data[:2]))
		if n < 4 || (n+3)&^3 > len(data) {
			return nil, errOfflineUnproven
		}
		kind := binary.NativeEndian.Uint16(data[2:4])
		id := kind & 0x3fff
		if _, duplicate := attrs[id]; duplicate {
			return nil, errOfflineUnproven
		}
		attrs[id] = offlineAttribute{kind & 0xc000, data[4:n]}
		data = data[(n+3)&^3:]
	}
	return attrs, nil
}

func (a offlineAttribute) scalar(n int) bool { return a.flags == 0 && len(a.value) == n }

func offlineAddressRow(data []byte, family byte, index uint32) error {
	if len(data) < 8 || data[0] != family {
		return errOfflineUnproven
	}
	if binary.NativeEndian.Uint32(data[4:8]) == index {
		return errOfflineDependency
	}
	return nil
}

func offlineRouteRow(data []byte, family byte, index uint32) error {
	if len(data) < 12 || data[0] != family || data[7] == 0 || data[7] > 11 {
		return errOfflineUnproven
	}
	attrs, err := offlineAttributes(data[12:])
	if err != nil {
		return err
	}
	if data[7] == 11 {
		return errOfflineUnproven
	}
	if data[7] <= 5 && attrs[3].value == nil && attrs[4].value == nil && attrs[9].value == nil {
		return errOfflineUnproven
	}
	return offlineRouteAttributes(attrs, family, index, false)
}

func offlineRouteAttributes(attrs map[uint16]offlineAttribute, family byte, index uint32, nextHop bool) error {
	size := 4
	if family == 10 {
		size = 16
	}
	for kind, a := range attrs {
		switch kind {
		case 3, 4: // RTA_IIF, RTA_OIF, across every routing table.
			if !a.scalar(4) || binary.NativeEndian.Uint32(a.value) == 0 {
				return errOfflineUnproven
			}
			if binary.NativeEndian.Uint32(a.value) == index {
				return errOfflineDependency
			}
		case 9: // RTA_MULTIPATH: every rtnexthop includes its device index.
			if nextHop || a.flags != 0 || len(a.value) == 0 {
				return errOfflineUnproven
			}
			for rest := a.value; len(rest) > 0; {
				if len(rest) < 8 {
					return errOfflineUnproven
				}
				n := int(binary.NativeEndian.Uint16(rest[:2]))
				if n < 8 || (n+3)&^3 > len(rest) {
					return errOfflineUnproven
				}
				device := binary.NativeEndian.Uint32(rest[4:8])
				if device == 0 {
					return errOfflineUnproven
				}
				if device == index {
					return errOfflineDependency
				}
				child, err := offlineAttributes(rest[8:n])
				if err != nil {
					return err
				}
				if err = offlineRouteAttributes(child, family, index, true); err != nil {
					return err
				}
				rest = rest[(n+3)&^3:]
			}
		case 1, 2, 5, 7: // destination, source, gateway, preferred source: never device references.
			if !a.scalar(size) {
				return errOfflineUnproven
			}
		case 6, 10, 11, 15, 16, 23, 25: // scalar priority/flow/table/mark/expiry/uid fields.
			if !a.scalar(4) {
				return errOfflineUnproven
			}
		case 12: // RTA_CACHEINFO has no link reference.
			if !a.scalar(32) {
				return errOfflineUnproven
			}
		case 8: // RTA_METRICS: numbered scalar metrics, not network devices.
			if a.flags != 0 && a.flags != 0x8000 {
				return errOfflineUnproven
			}
			metrics, err := offlineAttributes(a.value)
			if err != nil {
				return err
			}
			for key, metric := range metrics {
				if key == 16 { // RTAX_CC_ALGO string.
					if metric.flags != 0 || len(metric.value) < 2 || metric.value[len(metric.value)-1] != 0 {
						return errOfflineUnproven
					}
				} else if key == 0 || key > 17 || !metric.scalar(4) {
					return errOfflineUnproven
				}
			}
		case 24: // RTA_PAD.
			if !a.scalar(0) {
				return errOfflineUnproven
			}
		case 20, 26, 27: // preference, TTL propagation, IP protocol.
			if !a.scalar(1) {
				return errOfflineUnproven
			}
		case 28, 29: // ports.
			if !a.scalar(2) {
				return errOfflineUnproven
			}
		default:
			// In particular RTA_NH_ID and encapsulation require a separate
			// nexthop/tunnel dependency resolver; absence of OIF is no proof.
			return errOfflineUnproven
		}
	}
	return nil
}

func offlineRuleRow(data []byte, family byte, name string) error {
	if len(data) < 12 || data[0] != family || data[5] != 0 || data[6] != 0 {
		return errOfflineUnproven
	}
	switch data[7] {
	case 1, 2, 3, 6, 7, 8:
	default:
		return errOfflineUnproven
	}
	attrs, err := offlineAttributes(data[12:])
	if err != nil {
		return err
	}
	size := 4
	if family == 10 {
		size = 16
	}
	maxPrefix := byte(size * 8)
	if data[1] > maxPrefix || data[2] > maxPrefix {
		return errOfflineUnproven
	}
	flags := binary.NativeEndian.Uint32(data[8:12])
	if flags & ^uint32(0x1001f) != 0 {
		return errOfflineUnproven
	}
	unrelatedSelector := false
	for kind, a := range attrs {
		switch kind {
		case 3, 17: // FRA_IIFNAME/FRA_OIFNAME: exact kernel names, including detached selectors.
			if a.flags != 0 || len(a.value) < 2 || len(a.value) > 16 || a.value[len(a.value)-1] != 0 || bytes.IndexByte(a.value[:len(a.value)-1], 0) >= 0 {
				return errOfflineUnproven
			}
			if string(a.value[:len(a.value)-1]) == name {
				return errOfflineDependency
			}
			unrelatedSelector = true
		case 1, 2: // source/destination selector.
			if !a.scalar(size) {
				return errOfflineUnproven
			}
		case 4, 6, 10, 11, 14, 15, 16: // goto/priority/mark/flow/suppress prefix/table/mask.
			if !a.scalar(4) {
				return errOfflineUnproven
			}
		case 12: // tunnel id; network byte order is explicit.
			if len(a.value) != 8 || a.flags != 0 && a.flags != 0x4000 {
				return errOfflineUnproven
			}
		case 18: // 64-bit alignment padding.
			if !a.scalar(0) {
				return errOfflineUnproven
			}
		case 20: // UID range.
			if !a.scalar(8) {
				return errOfflineUnproven
			}
		case 21, 22: // origin/IP protocol.
			if !a.scalar(1) {
				return errOfflineUnproven
			}
		case 23, 24: // source/destination port ranges.
			if !a.scalar(4) {
				return errOfflineUnproven
			}
		default:
			// Interface-group and l3mdev selectors need a further relation proof.
			return errOfflineUnproven
		}
	}
	if data[1] != 0 && attrs[1].value == nil || data[2] != 0 && attrs[2].value == nil {
		return errOfflineUnproven
	}
	if data[7] == 1 && data[4] == 0 && (attrs[15].value == nil || binary.NativeEndian.Uint32(attrs[15].value) == 0) {
		return errOfflineUnproven
	}
	if data[7] == 2 && (attrs[4].value == nil || binary.NativeEndian.Uint32(attrs[4].value) == 0) {
		return errOfflineUnproven
	}
	// Explicit non-inverted selectors for another device cannot select this
	// attachment. Ordinary lookup and terminal rules are classifiable because
	// the caller independently checks every IPv4/IPv6 routing table twice.
	if unrelatedSelector && flags&2 == 0 {
		return nil
	}
	if flags&(2|4) != 0 {
		return errOfflineUnproven
	}
	switch data[7] {
	case 1, 3, 6, 7, 8:
		return nil
	}
	return errOfflineUnproven // e.g. an unresolved/goto or unknown rule action.
}
