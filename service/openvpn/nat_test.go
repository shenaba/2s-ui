package openvpn

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Simulate iptables -S, including quoted comments and canonical -A output
// for inserted rules. This test never calls a host networking utility.
func TestFirewallReconcileAndRemove(t *testing.T) {
	const unrelated = "-A FORWARD -s 10.8.0.0/24 -j DROP"
	lines := map[string][]string{"filter": {unrelated}}
	writes := 0
	run := func(name string, args ...string) (string, error) {
		if name != "iptables" || len(args) < 6 || strings.Join(args[:3], " ") != "-w 2 -t" {
			t.Fatalf("unexpected command %s %v", name, args)
		}
		table, action, chain := args[3], args[4], args[5]
		if table == "filter" && chain != "FORWARD" || table == "nat" && chain != "POSTROUTING" {
			t.Fatalf("unexpected table/chain %s %s", table, chain)
		}
		if action == "-S" {
			return strings.Join(lines[table], "\n"), nil
		}
		writes++
		fields := slices.Clone(args[5:])
		i := slices.Index(fields, "--comment")
		if i < 0 || i+1 >= len(fields) {
			t.Fatal("missing owner marker")
		}
		fields[i+1] = fmt.Sprintf("%q", fields[i+1])
		row := "-A " + strings.Join(fields, " ")
		switch action {
		case "-A", "-I":
			lines[table] = append(lines[table], row)
		case "-D":
			i := slices.Index(lines[table], row)
			if i < 0 {
				t.Fatalf("deleting unknown rule %s", row)
			}
			lines[table] = slices.Delete(lines[table], i, i+1)
		default:
			t.Fatalf("unexpected action %s", action)
		}
		return "", nil
	}
	apply := func(tag, pool string, n int) {
		t.Helper()
		if err := syncFirewall(tag, pool, "eth0", run); err != nil {
			t.Fatal(err)
		}
		if len(lines["filter"]) != 2*n+1 || len(lines["nat"]) != n || lines["filter"][0] != unrelated {
			t.Fatalf("wrong firewall after %s: %v", tag, lines)
		}
	}
	apply("eu", "10.8.0.0/24", 1)
	apply("eu", "10.8.0.0/24", 1)
	if writes != 3 {
		t.Fatalf("unchanged config rewrote rules: %d writes", writes)
	}
	apply("eu-2", "10.8.0.0/24", 2)
	apply("eu", "10.9.0.0/24", 2)
	if !strings.Contains(lines["nat"][1], "10.9.0.0/24") {
		t.Fatal("pool change did not replace MASQUERADE rule")
	}
	apply("eu", "", 1)
	for _, rule := range lines["filter"][1:] {
		if !strings.Contains(rule, tunnelName("eu-2")) || strings.Contains(rule, "10.9.0.0/24") {
			t.Fatalf("wrong remaining rule %s", rule)
		}
	}
	apply("eu-2", "", 0)
	apply("eu-2", "", 0)
}
