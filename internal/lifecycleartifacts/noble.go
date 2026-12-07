package lifecycleartifacts

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
)

type pinnedFile struct {
	name string
	size int64
	hash string
}

type pinnedNobleBuild struct {
	release, database, switching string
	common, network, python      pinnedFile
}

var priorSchema = pinnedFile{"vswitch.ovsschema", 27587, "4dd66f8dd00d0fa51bf4dfbb3ed75741b9031a4b2cb660ee558c4d368a87e221"}
var targetSchema = pinnedFile{"vswitch.ovsschema", 27587, "c18c754664bdb880c73d7ba49553fc898c43b1b8fbc80b6c0e53162b3cd36fba"}

// Pins come from the signature and payload reports of the native Noble
// rehearsal, run 46395151316, for the Ubuntu snapshot 20261126T000000Z.
var nobleBuilds = map[string][2]pinnedNobleBuild{
	"amd64": {
		{
			release: "3.3.0-1ubuntu3.2", database: "b9f7f7e139c59ba7de7afa7fe3a61816a4a44984794067ce1ec7c86a368c5b4e",
			switching: "49f4282f37f6b6320b8cb7c0dfe4a829fedb1f88e3e15ae51232732c31f6010c",
			common:    pinnedFile{"openvswitch-common.deb", 1039866, "72ef462d3353005bf11bede16032db94707e7c4cd5b01e98f03f02a94be42398"},
			network:   pinnedFile{"openvswitch-switch.deb", 1606714, "f0cc168287fe1d990497f425d8c8de6e06cf1f601e4914c336128960a4a49612"},
			python:    pinnedFile{"python3-openvswitch.deb", 1031194, "5c1a0cb7286c3d40878f985a4215e9e5bf7b89a97df64771e2e7573f14458378"},
		},
		{
			release: "3.3.9-0ubuntu0.24.04.1", database: "1de46a6d6d8d3ee500036c5402dcc1b14df302dbcef78345bc4f36fcb9410dfc",
			switching: "c3e3ef2ec8411a5f99a529368c9379f3035b6d5115396948b84d5b381a6081d4",
			common:    pinnedFile{"openvswitch-common.deb", 1044092, "5f6a21e2b1b1695549a11506e1b686cd00236a65813515a3e0629028e791e941"},
			network:   pinnedFile{"openvswitch-switch.deb", 1612014, "7a9a359d6a3bc207b210ef2cf6b9f11244f89eb2a910b4ba863ebef08e85dd0a"},
			python:    pinnedFile{"python3-openvswitch.deb", 1033930, "7b19b7fd243c13ddf97adc57caf59510da549778072ea1b90e65109df71ceb91"},
		},
	},
	"arm64": {
		{
			release: "3.3.0-1ubuntu1", database: "759f2aded2a1b4d1439582046441cf5a53477ef6e912b30ef185777eef166202",
			switching: "7ce4fa7bed7045f7b1b6335c184358e5d9d598afbdcc796dbee7bedbae81f053",
			common:    pinnedFile{"openvswitch-common.deb", 1057778, "582c39fd9667a339af59a951597a69ddd85db1637a43e5431aa848acc5aefbdd"},
			network:   pinnedFile{"openvswitch-switch.deb", 1609830, "a6a1176733fa34216dc621cdd2c176ac854e31ab85cc96ba7af42664645bc180"},
			python:    pinnedFile{"python3-openvswitch.deb", 1026458, "16905933421ecf32ad0b45babc2d8c3fb819da0f5165d2b126e113b675479078"},
		},
		{
			release: "3.3.9-0ubuntu0.24.04.1", database: "ff0733047fb01d916723221c30a6953aa075fa3f7b47ffe208d46c2d430fad51",
			switching: "f4d7268669441b80f9c259f19d5f259e602c9f5402d8627a284f9e87f5488f92",
			common:    pinnedFile{"openvswitch-common.deb", 1062180, "087671646dee4bedc9de360ff803f6fd39c48e2141294f20819cf569147259c9"},
			network:   pinnedFile{"openvswitch-switch.deb", 1617638, "0bc31001d400e96cd60666059a04b16bc18dc2c2e8638dd66c16da20bb3467c7"},
			python:    pinnedFile{"python3-openvswitch.deb", 1030954, "ed1aa87526344a2eebea3bb7a7f5b4bb705c3f606e833d815b1d98c219fb29dd"},
		},
	},
}

// The label, architecture, ordered roles and pinned hashes define a complete
// archive set. Source and target have the same role ordering.
func nobleArchiveSetSHA256(arch string, pins [2]pinnedNobleBuild) string {
	hash := sha256.New()
	for _, value := range []string{"ovs-webui.noble-stock-archive-set.v1", arch} {
		hash.Write([]byte(value + "\n"))
	}
	for _, build := range pins {
		hash.Write([]byte(build.release + "\n"))
		for _, role := range []pinnedFile{build.common, build.network, build.python} {
			hash.Write([]byte(role.name + "=" + role.hash + "\n"))
		}
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func acceptsNobleBuild(pin pinnedNobleBuild, build lifecycle.Build) bool {
	version, _, _ := strings.Cut(pin.release, "-")
	return build.Source == lifecycle.SourceDEB && build.Version == version && build.PackageRelease == pin.release &&
		build.DatabaseSHA256 == pin.database && build.SwitchSHA256 == pin.switching
}
