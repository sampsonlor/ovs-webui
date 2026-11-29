//go:build linux

package fieldexecution

import (
	"net"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/execution"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/safety"
)

func offlineAttachmentFixture(t *testing.T) (*fixture, string, string, string) {
	f, bridge, _ := topologyFixture(t, true)
	name, peer := "oa"+repository.NewID()[:8], "op"+repository.NewID()[:8]
	f.run("ip", "link", "add", name, "type", "veth", "peer", "name", peer)
	t.Cleanup(func() { _ = exec.Command("ip", "link", "del", name).Run() })
	for _, device := range []string{name, peer} {
		// addrgenmode none suppresses link-local addresses but still permits the
		// kernel's IPv6 multicast route when a link comes up. Only the isolated
		// fixture disables IPv6 to create a genuinely dependency-free device.
		f.run("ip", "link", "set", device, "addrgenmode", "none")
		f.run("sysctl", "-q", "-w", "net.ipv6.conf."+device+".disable_ipv6=1")
		f.run("ip", "link", "set", device, "up")
	}
	f.grantTopology(bridge, []string{name})
	return f, bridge, name, peer
}

func offlineAttachmentRequest(f *fixture, bridge, name string) execution.Request {
	return f.prepareTopology(f.topologyNode("Bridge", bridge).Binding, "port.create", candidate.TopologyRequest{Name: name, NativeType: "system"})
}

func TestNativeTopologyOfflineAttachment(t *testing.T) {
	if os.Getenv("OVS_EXECUTION_NATIVE_TEST") != "1" {
		t.Skip("explicit isolated native offline attachment matrix")
	}
	self, err := os.Stat("/proc/self/ns/net")
	must(t, err)
	host, err := os.Stat("/proc/1/ns/net")
	must(t, err)
	if os.Geteuid() != 0 || os.SameFile(self, host) {
		t.Fatal("root in a throwaway network namespace is required before fixture creation")
	}
	for _, dependency := range []string{"main-route", "other-table-route", "ipv6-route", "iif-rule", "oif-rule", "link-local-address", "kernel-ipv6-multicast-route"} {
		t.Run(dependency+"_rejects_prepare_without_mutation", func(t *testing.T) {
			f, bridge, name, _ := offlineAttachmentFixture(t)
			in := offlineAttachmentRequest(f, bridge, name)
			if dependency == "ipv6-route" || dependency == "link-local-address" {
				f.run("sysctl", "-q", "-w", "net.ipv6.conf."+name+".disable_ipv6=0")
				// Test the requested IPv6 dependency in isolation by removing
				// the automatically created route on this throwaway interface.
				if f.run("ip", "-6", "route", "show", "table", "local", "exact", "ff00::/8", "dev", name) != "" {
					f.run("ip", "-6", "route", "del", "multicast", "ff00::/8", "table", "local", "dev", name)
				}
			}
			_, err := f.executor.Prepare(f.ctx, repository.NewID(), candidate.Digest("offline-dependency-free-control"), in.Envelope)
			must(t, err)
			switch dependency {
			case "main-route":
				f.run("ip", "-4", "route", "add", "203.0.113.41/32", "dev", name)
			case "other-table-route":
				f.run("ip", "-4", "route", "add", "203.0.113.42/32", "dev", name, "table", "201")
			case "ipv6-route":
				f.run("ip", "-6", "route", "add", "2001:db8:49::/64", "dev", name, "table", "201")
			case "iif-rule", "oif-rule":
				selector := dependency[:3]
				f.run("ip", "-4", "rule", "add", "pref", "29001", selector, name, "lookup", "201")
				t.Cleanup(func() { _ = exec.Command("ip", "-4", "rule", "del", "pref", "29001").Run() })
			case "link-local-address":
				f.run("ip", "-6", "address", "add", "fe80::49/64", "dev", name)
			case "kernel-ipv6-multicast-route":
				f.run("sysctl", "-q", "-w", "net.ipv6.conf."+name+".disable_ipv6=0")
				if f.run("ip", "-6", "route", "show", "table", "local", "exact", "ff00::/8", "dev", name) == "" {
					t.Fatal("kernel did not publish its IPv6 multicast route")
				}
			}
			_, err = f.executor.Prepare(f.ctx, repository.NewID(), candidate.Digest("offline-dependency-denial"), in.Envelope)
			if err == nil || err.Error() != "HOST_NETWORK_DEPENDENCY_REQUIRES_SEPARATE_WORKFLOW" || f.proxy.sent.Load() != 0 || f.vs("--if-exists", "get", "Interface", name, "_uuid") != "" {
				t.Fatal("existing host dependency admitted or wrote OVS", err)
			}
		})
	}
	t.Run("late_route_after_admission_blocks_transport", func(t *testing.T) {
		f, bridge, name, _ := offlineAttachmentFixture(t)
		in := offlineAttachmentRequest(f, bridge, name)
		plan, err := f.executor.Prepare(f.ctx, repository.NewID(), candidate.Digest("late-host-route"), in.Envelope)
		must(t, err)
		out := f.executor.Commit(f.ctx, plan, func() error {
			f.run("ip", "-4", "route", "add", "203.0.113.43/32", "dev", name, "table", "202")
			return nil
		})
		if out.Commit != "rejected" || out.Reason != "topology-host-dependency-changed" || f.proxy.sent.Load() != 0 || f.vs("--if-exists", "get", "Interface", name, "_uuid") != "" {
			t.Fatal("late host route admitted", out)
		}
	})
	t.Run("unrelated_policy_allows_safe_apply_then_timeout_rollback", func(t *testing.T) {
		f, bridge, name, peer := offlineAttachmentFixture(t)
		original, err := net.InterfaceByName(name)
		must(t, err)
		f.run("ip", "-4", "route", "add", "203.0.113.44/32", "dev", peer, "table", "203")
		f.run("ip", "-4", "rule", "add", "pref", "29003", "iif", peer, "lookup", "203")
		t.Cleanup(func() { _ = exec.Command("ip", "-4", "rule", "del", "pref", "29003").Run() })
		var offset atomic.Int64
		f.configureSafety(&offset)
		in := offlineAttachmentRequest(f, bridge, name)
		id := f.safeApply(in)
		f.waitTopology(id, "awaiting-confirmation")
		if f.vs("port-to-br", name) != bridge {
			t.Fatal("first attachment not applied")
		}
		offset.Store(int64(safety.ConfirmationWindow + time.Second))
		f.waitTopology(id, "rolled-back")
		f.graphAbsent(in.Envelope.Candidate.Intents[0])
		current, err := net.InterfaceByName(name)
		must(t, err)
		if current.Index != original.Index || f.proxy.sent.Load() != 2 {
			t.Fatal("timeout rollback replaced host device or replayed mutation")
		}
		if f.run("ip", "-4", "route", "show", "table", "203", "dev", peer) == "" {
			t.Fatal("unrelated route removed")
		}
	})
	t.Run("external_route_after_apply_blocks_compensation", func(t *testing.T) {
		f, bridge, name, _ := offlineAttachmentFixture(t)
		var offset atomic.Int64
		f.configureSafety(&offset)
		id := f.safeApply(offlineAttachmentRequest(f, bridge, name))
		f.waitTopology(id, "awaiting-confirmation")
		f.run("ip", "-4", "route", "add", "203.0.113.45/32", "dev", name, "table", "204")
		f.decide(id, "rollback")
		f.waitTopology(id, "rollback-conflict")
		if f.proxy.sent.Load() != 1 || f.vs("port-to-br", name) != bridge || f.run("ip", "-4", "route", "show", "table", "204", "dev", name) == "" {
			t.Fatal("compensation overwrote externally acquired routing state")
		}
	})
}
