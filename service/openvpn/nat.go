package openvpn

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Stable, tag-specific interface names keep forwarding scoped to the
// listener. Linux IFNAMSIZ leaves 15 bytes before the terminating NUL.
func tunnelName(tag string) string {
	sum := sha256.Sum256([]byte(tag))
	return fmt.Sprintf("tun%x", sum[:6])
}

func runNetworkCommand(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func defaultIface() (string, error) {
	out, err := runNetworkCommand("ip", "route", "get", "1.1.1.1")
	if err != nil {
		return "", err
	}
	fields := strings.Fields(out)
	for i, f := range fields {
		if f == "dev" && i+1 < len(fields) {
			return fields[i+1], nil
		}
	}
	return "", fmt.Errorf("default route: no dev in %q", strings.TrimSpace(out))
}

// Never change a host-wide forwarding policy as a side effect of a save.
// Operators may enable it on the host or in the container's sysctls.
func EnsureNAT(tag, pool string) error {
	forward, err := os.ReadFile("/proc/sys/net/ipv4/ip_forward")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(forward)) != "1" {
		return errors.New("OpenVPN requires net.ipv4.ip_forward=1 on the Linux host")
	}
	iface, err := defaultIface()
	if err != nil {
		return err
	}
	return syncFirewall(tag, pool, iface, runNetworkCommand)
}

func RemoveNAT(tag string) error {
	return syncFirewall(tag, "", "", runNetworkCommand)
}

type firewallRule struct {
	table, chain, action string
	args                 []string
}

func rulesFor(tag, pool, iface string) []firewallRule {
	if pool == "" {
		return nil
	}
	tun := tunnelName(tag)
	return []firewallRule{
		{"nat", "POSTROUTING", "-A", []string{"-s", pool, "-o", iface, "-j", "MASQUERADE"}},
		{"filter", "FORWARD", "-I", []string{"-i", tun, "-s", pool, "-o", iface, "-j", "ACCEPT"}},
		{"filter", "FORWARD", "-I", []string{"-i", iface, "-o", tun, "-d", pool, "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED", "-j", "ACCEPT"}},
	}
}

// The per-rule digest changes with the pool and interface. Read back the
// exact installed arguments for deletion since iptables normalizes their
// order. Our own comments and generated rule arguments contain no spaces.
func syncFirewall(tag, pool, iface string, run func(string, ...string) (string, error)) error {
	owner := "sui-ovpn-" + tunnelName(tag) + ":"
	rules := rulesFor(tag, pool, iface)
	wanted := make(map[string]bool, len(rules))
	markers := make([]string, len(rules))
	for i, r := range rules {
		sum := sha256.Sum256([]byte(strings.Join(r.args, "\x00")))
		markers[i] = fmt.Sprintf("%s%x", owner, sum[:8])
		wanted[markers[i]] = true
	}
	var failures []error
	for _, c := range [][2]string{{"filter", "FORWARD"}, {"nat", "POSTROUTING"}} {
		table, chain := c[0], c[1]
		out, err := run("iptables", "-w", "2", "-t", table, "-S", chain)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		for _, line := range strings.Split(out, "\n") {
			fields := strings.Fields(line)
			if len(fields) < 4 || fields[0] != "-A" || fields[1] != chain {
				continue
			}
			for i := 2; i+1 < len(fields); i++ {
				if fields[i] != "--comment" {
					continue
				}
				marker := strings.Trim(fields[i+1], `"`)
				if !strings.HasPrefix(marker, owner) {
					break
				}
				if wanted[marker] {
					delete(wanted, marker)
					break
				}
				fields[i+1] = marker
				args := append([]string{"-w", "2", "-t", table, "-D"}, fields[1:]...)
				if _, err := run("iptables", args...); err != nil {
					failures = append(failures, err)
				}
				break
			}
		}
	}
	if len(failures) > 0 {
		return errors.Join(failures...)
	}
	for i, r := range rules {
		if !wanted[markers[i]] {
			continue
		}
		args := append([]string{"-w", "2", "-t", r.table, r.action, r.chain, "-m", "comment", "--comment", markers[i]}, r.args...)
		if _, err := run("iptables", args...); err != nil {
			return err
		}
	}
	return nil
}
