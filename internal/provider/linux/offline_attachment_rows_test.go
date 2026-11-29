package linux

import (
	"encoding/binary"
	"errors"
	"testing"
)

func offlineTestAttr(kind uint16, value []byte) []byte {
	r := make([]byte, (len(value)+7)&^3)
	binary.NativeEndian.PutUint16(r[:2], uint16(4+len(value)))
	binary.NativeEndian.PutUint16(r[2:4], kind)
	copy(r[4:], value)
	return r
}
func offlineTestNumber(n uint32) []byte {
	r := make([]byte, 4)
	binary.NativeEndian.PutUint32(r, n)
	return r
}
func offlineTestRow(family, kind byte, attrs ...[]byte) []byte {
	r := make([]byte, 12)
	r[0], r[4], r[7] = family, 254, kind
	for _, a := range attrs {
		r = append(r, a...)
	}
	return r
}

func TestOfflineAttachmentRejectsAddressAndRoutesWithoutGlobalAddress(t *testing.T) {
	for _, family := range []byte{2, 10} {
		address := make([]byte, 8)
		address[0] = family
		binary.NativeEndian.PutUint32(address[4:], 7)
		if !errors.Is(offlineAddressRow(address, family, 7), errOfflineDependency) {
			t.Fatal("address admitted", family)
		}
		if err := offlineAddressRow(address, family, 8); err != nil {
			t.Fatal("unrelated address rejected", err)
		}
		for _, table := range []uint32{254, 255, 321} {
			for _, deviceAttr := range []uint16{3, 4} {
				row := offlineTestRow(family, 1, offlineTestAttr(15, offlineTestNumber(table)), offlineTestAttr(deviceAttr, offlineTestNumber(7)))
				if !errors.Is(offlineRouteRow(row, family, 7), errOfflineDependency) {
					t.Fatal("address-free route admitted", family, table, deviceAttr)
				}
				if err := offlineRouteRow(row, family, 8); err != nil {
					t.Fatal("unrelated route rejected", err)
				}
			}
		}
	}
}

func TestOfflineAttachmentMultipathAndIndirectRoutes(t *testing.T) {
	for _, index := range []uint32{7, 8} {
		hop := make([]byte, 8)
		binary.NativeEndian.PutUint16(hop[:2], 8)
		binary.NativeEndian.PutUint32(hop[4:], index)
		err := offlineRouteRow(offlineTestRow(2, 1, offlineTestAttr(9, hop)), 2, 7)
		if index == 7 && !errors.Is(err, errOfflineDependency) || index == 8 && err != nil {
			t.Fatalf("multipath index=%d err=%v", index, err)
		}
	}
	for _, attrs := range [][][]byte{
		{offlineTestAttr(30, offlineTestNumber(5))},                                         // RTA_NH_ID cannot hide an unresolved device.
		{offlineTestAttr(4, offlineTestNumber(8)), offlineTestAttr(22, []byte{1, 2, 3, 4})}, // RTA_ENCAP.
		{offlineTestAttr(9, []byte{7, 0, 0, 0, 7, 0, 0, 0})},
		{},
	} {
		if !errors.Is(offlineRouteRow(offlineTestRow(2, 1, attrs...), 2, 7), errOfflineUnproven) {
			t.Fatal("unclassifiable route admitted", attrs)
		}
	}
}

func TestOfflineAttachmentRulesPreserveProvablyUnrelatedPolicies(t *testing.T) {
	for _, family := range []byte{2, 10} {
		base := [][]byte{offlineTestAttr(15, offlineTestNumber(321)), offlineTestAttr(14, offlineTestNumber(^uint32(0))), offlineTestAttr(21, []byte{2})}
		if err := offlineRuleRow(offlineTestRow(family, 1, base...), family, "test0"); err != nil {
			t.Fatal("independent table policy rejected", err)
		}
		for _, selector := range []uint16{3, 17} {
			row := offlineTestRow(family, 1, append(append([][]byte{}, base...), offlineTestAttr(selector, []byte("test0\x00")))...)
			if !errors.Is(offlineRuleRow(row, family, "test0"), errOfflineDependency) {
				t.Fatal("direct interface policy admitted", family, selector)
			}
			row = offlineTestRow(family, 2, append(append([][]byte{}, base...), offlineTestAttr(4, offlineTestNumber(30000)), offlineTestAttr(selector, []byte("other0\x00")))...)
			if err := offlineRuleRow(row, family, "test0"); err != nil {
				t.Fatal("unrelated rule rejected", err)
			}
			binary.NativeEndian.PutUint32(row[8:12], 2)
			if !errors.Is(offlineRuleRow(row, family, "test0"), errOfflineUnproven) {
				t.Fatal("inverted selector accepted as unrelated")
			}
		}
	}
}

func TestOfflineAttachmentMalformedAndUnknownPolicyFailClosed(t *testing.T) {
	for _, row := range [][]byte{
		{}, make([]byte, 11),
		offlineTestRow(2, 255, offlineTestAttr(3, []byte("other0\x00"))),
		offlineTestRow(2, 2), // indirect goto path without a separate rule graph proof.
		offlineTestRow(2, 1, offlineTestAttr(19, []byte{1})),            // FRA_L3MDEV.
		offlineTestRow(2, 1, offlineTestAttr(13, offlineTestNumber(1))), // interface group.
		offlineTestRow(2, 1, offlineTestAttr(25, offlineTestNumber(1))), // future UAPI.
		offlineTestRow(2, 1, offlineTestAttr(17, []byte("test0"))),      // missing NUL.
		offlineTestRow(2, 1, offlineTestAttr(17, []byte("other0\x00test0\x00"))),
		offlineTestRow(2, 1, offlineTestAttr(15, []byte{1})),
		offlineTestRow(2, 1, offlineTestAttr(15, offlineTestNumber(254)), offlineTestAttr(15, offlineTestNumber(321))),
		offlineTestRow(2, 1, offlineTestAttr(15|0x8000, offlineTestNumber(254))),
	} {
		if !errors.Is(offlineRuleRow(row, 2, "test0"), errOfflineUnproven) {
			t.Fatalf("unproven policy admitted: %x", row)
		}
	}
	if err := offlineAddressRow(make([]byte, 7), 2, 7); !errors.Is(err, errOfflineUnproven) {
		t.Fatal("short address admitted")
	}
	if _, err := offlineAttributes([]byte{8, 0, 1, 0}); !errors.Is(err, errOfflineUnproven) {
		t.Fatal("truncated attribute admitted")
	}
}
