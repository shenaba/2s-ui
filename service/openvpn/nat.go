package openvpn

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Every client in the pool shares the server's own IP on the way out — that
// is the whole point of a VPN node. Without MASQUERADE the exit packets keep
// the 10.8.0.x source address, the replies can never come back, and the
// tunnel is "connected" while carrying nothing: Google unreachable, ping0
// showing the real ISP. The rule is tagged with a comment so cleanup only
// ever touches this panel's own rules.
func natComment(tag string) string {
	return "sui-ovpn-" + tag
}

// natArgs is the rule body shared by the -C/-A/-D invocations.
func natArgs(pool, iface, tag string) []string {
	return []string{
		"POSTROUTING", "-s", pool, "-o", iface, "-j", "MASQUERADE",
		"-m", "comment", "--comment", natComment(tag),
	}
}

// defaultIface is the interface that reaches the internet right now: parse
// `ip route get` for a known public address instead of guessing eth0.
func defaultIface() (string, error) {
	out, err := exec.Command("ip", "route", "get", "1.1.1.1").Output()
	if err != nil {
		return "", fmt.Errorf("default route: %w", err)
	}
	for i, f := range strings.Fields(string(out)) {
		if f == "dev" && i+1 < len(strings.Fields(string(out))) {
			return strings.Fields(string(out))[i+1], nil
		}
	}
	return "", fmt.Errorf("default route: no dev in %q", strings.TrimSpace(string(out)))
}

// EnsureNAT makes forwarding work for one inbound: ip_forward on (idempotent,
// best effort — a container without the sysctl still gets the rule), the
// MASQUERADE rule present exactly once, and the pool permitted through the
// FORWARD chain. That last one matters on machines whose FORWARD policy is
// DROP (the default wherever Docker installed its own chains): MASQUERADE
// alone leaves the tunnel "connected" while every forwarded packet dies in
// the filter table. Safe to call on every save.
func EnsureNAT(tag, pool string) error {
	_ = os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1"), 0644)

	iface, err := defaultIface()
	if err != nil {
		return err
	}
	args := natArgs(pool, iface, tag)
	check := append([]string{"iptables", "-t", "nat", "-C"}, args...)
	if err := exec.Command(check[0], check[1:]...).Run(); err != nil {
		add := append([]string{"iptables", "-t", "nat", "-A"}, args...)
		if out, err := exec.Command(add[0], add[1:]...).CombinedOutput(); err != nil {
			return fmt.Errorf("iptables MASQUERADE: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	return ensureForward(pool)
}

// ensureForward inserts the pool's ACCEPT rules at the top of the FORWARD
// chain, before anything Docker-specific can drop them. Idempotent.
func ensureForward(pool string) error {
	for _, dir := range []string{"-s", "-d"} {
		args := []string{"FORWARD", dir, pool, "-j", "ACCEPT",
			"-m", "comment", "--comment", "sui-ovpn-fwd-" + pool}
		check := append([]string{"iptables", "-C"}, args...)
		if err := exec.Command(check[0], check[1:]...).Run(); err == nil {
			continue
		}
		add := append([]string{"iptables", "-I"}, args...)
		if out, err := exec.Command(add[0], add[1:]...).CombinedOutput(); err != nil {
			return fmt.Errorf("iptables FORWARD: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

// RemoveNAT drops every MASQUERADE rule this panel tagged for the inbound,
// whatever interface or pool it was created with. Missing rules are fine.
func RemoveNAT(tag string) error {
	out, err := exec.Command("iptables-save", "-t", "nat").Output()
	if err != nil {
		return fmt.Errorf("iptables-save: %w", err)
	}
	marker := "--comment " + natComment(tag)
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "-A POSTROUTING ") || !strings.Contains(line, marker) {
			continue
		}
		args := append([]string{"iptables", "-t", "nat"}, strings.Split(strings.Replace(line, "-A POSTROUTING ", "-D POSTROUTING ", 1), " ")...)
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			return fmt.Errorf("iptables -D: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}
