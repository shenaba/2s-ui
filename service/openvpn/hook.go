package openvpn

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/shenaba/2s-ui/config"
	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

// RunHook implements `sui openvpn-hook connect|disconnect <tag>`: the
// client-connect / client-disconnect script server.conf points at. It runs as
// a short-lived separate process spawned by openvpn, so it opens the database
// itself and talks back to openvpn through its exit code — exit 1 refuses the
// handshake for real, on the server, before any data flows (spec §5.4).
func RunHook(args []string) {
	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: openvpn-hook connect|disconnect <tag>")
		os.Exit(2)
	}
	action, tag := args[0], args[1]
	cn := os.Getenv("common_name")
	if !validTag(tag) || !validName(cn) || cn == "UNDEF" {
		fmt.Fprintln(os.Stderr, "openvpn-hook: invalid tag or common name")
		os.Exit(1)
	}

	switch action {
	case "connect":
		// The panel has migrated the database before starting the listener.
		// A handshake must not run migrations or take their write locks.
		if err := database.OpenDB(config.GetDBPath()); err != nil {
			hookLogf(tag, "db open failed: %v", err)
			os.Exit(1)
		}
		connect(tag, cn)
	case "disconnect":
		disconnect(tag, cn)
	default:
		fmt.Fprintf(os.Stderr, "openvpn-hook: unknown action %q\n", action)
		os.Exit(2)
	}
}

// connect is the gate: quota, expiry, enable, and membership of the client on
// this inbound. Every rejection lands in hook.log with its reason.
func connect(tag, cn string) {
	client, err := findClient(cn)
	if err != nil {
		hookLogf(tag, "REJECT %s: client not found", cn)
		os.Exit(1)
	}
	if !client.Enable {
		hookLogf(tag, "REJECT %s: client disabled", cn)
		os.Exit(1)
	}
	now := time.Now().Unix()
	if client.Expiry > 0 && client.Expiry <= now {
		hookLogf(tag, "REJECT %s: client expired", cn)
		os.Exit(1)
	}
	used := client.Up + client.Down
	if client.Volume > 0 && used >= client.Volume {
		hookLogf(tag, "REJECT %s: quota exceeded (used %d of %d)", cn, used, client.Volume)
		os.Exit(1)
	}
	inbound, err := loadInbound(tag)
	if err != nil {
		hookLogf(tag, "ERROR %s: %v", cn, err)
		os.Exit(1)
	}
	if !inbound.Enable {
		hookLogf(tag, "REJECT %s: inbound disabled", cn)
		os.Exit(1)
	}
	if err = checkMembership(inbound, client); err != nil {
		hookLogf(tag, "REJECT %s: %v", cn, err)
		os.Exit(1)
	}
	if err = EnsureClientCert(cn); err != nil {
		hookLogf(tag, "REJECT %s: client cert: %v", cn, err)
		os.Exit(1)
	}
	if err = writeCcd(tag, inbound.Options, cn, client.Id); err != nil {
		hookLogf(tag, "ERROR %s: ccd: %v", cn, err)
		os.Exit(1)
	}
	hookLogf(tag, "ACCEPT %s (used %d/%d)", cn, used, client.Volume)
	os.Exit(0)
}

// disconnect only logs. The session bytes it sees are already in the panel:
// the stats loop drains status.log incrementally while the client is
// connected, and inserting the same session again would double-count.
// (Documented deviation from spec §5.4's disconnect insert; see
// 实现说明.md.)
func disconnect(tag, cn string) {
	recv, _ := strconv.ParseInt(os.Getenv("bytes_received"), 10, 64)
	sent, _ := strconv.ParseInt(os.Getenv("bytes_sent"), 10, 64)
	hookLogf(tag, "DISCONNECT %s: session recv=%d sent=%d", cn, recv, sent)
	os.Exit(0)
}

func findClient(name string) (model.Client, error) {
	var client model.Client
	err := database.GetDB().Model(model.Client{}).Where("name = ?", name).First(&client).Error
	return client, err
}

func loadInbound(tag string) (model.Inbound, error) {
	var inbound model.Inbound
	err := database.GetDB().Model(model.Inbound{}).Where("tag = ? AND node_id IS NULL AND type = ?", tag, "openvpn").First(&inbound).Error
	return inbound, err
}

// checkMembership requires the client to be assigned to this inbound in the
// panel, the same rule every other listener enforces through its user table.
// Mirror exception: openvpn inbounds sharing one non-empty description are a
// transport pair (udp + tcp of the same node), so being assigned to either
// side grants the other — otherwise every mirror node would need its own
// manual re-assignment before the client's automatic udp→tcp failover could
// ever fire.
func checkMembership(inbound model.Inbound, client model.Client) error {
	var ids []uint
	if len(client.Inbounds) > 0 {
		if err := json.Unmarshal(client.Inbounds, &ids); err != nil {
			return fmt.Errorf("client inbounds: %v", err)
		}
	}
	for _, id := range ids {
		if id == inbound.Id {
			return nil
		}
	}
	opts, err := ParseOptions(inbound.Options)
	if err != nil {
		return fmt.Errorf("inbound options: %v", err)
	}
	label := opts.Description
	if strings.TrimSpace(label) == "" {
		return fmt.Errorf("client is not assigned to inbound %s", inbound.Tag)
	}
	var others []model.Inbound
	if err := database.GetDB().
		Model(model.Inbound{}).
		Where("type = ? AND node_id IS NULL AND enable = ? AND id IN ?", "openvpn", true, ids).
		Find(&others).Error; err != nil {
		return fmt.Errorf("mirror lookup: %v", err)
	}
	for _, o := range others {
		opts, err := ParseOptions(o.Options)
		if err == nil && strings.TrimSpace(opts.Description) == strings.TrimSpace(label) {
			return nil
		}
	}
	return fmt.Errorf("client is not assigned to inbound %s", inbound.Tag)
}

// Keep the historical /24 mapping, but stay inside smaller pools and
// use all host bits on larger ones. Reserve network, server and broadcast.
func writeCcd(tag string, options json.RawMessage, cn string, clientId uint) error {
	opts, err := ParseOptions(options)
	if err != nil {
		return err
	}
	prefix, err := netip.ParsePrefix(opts.Pool)
	if err != nil {
		return err
	}
	base := prefix.Masked().Addr().As4()
	usable := (uint64(1) << (32 - prefix.Bits())) - 3
	offset := 2 + uint64(clientId)%usable
	binary.BigEndian.PutUint32(base[:], binary.BigEndian.Uint32(base[:])+uint32(offset))
	ip := netip.AddrFrom4(base).String()

	ccd := filepath.Join(runDir(tag), "ccd")
	if err := os.MkdirAll(ccd, 0755); err != nil {
		return err
	}
	mask := net.IP(net.CIDRMask(prefix.Bits(), 32)).String()
	line := fmt.Sprintf("ifconfig-push %s %s\n", ip, mask)
	return os.WriteFile(filepath.Join(ccd, cn), []byte(line), 0644)
}

// hookLogf appends to the inbound's hook log. Best effort: a failed log
// write must not turn an ACCEPT into a rejection.
func hookLogf(tag, format string, args ...any) {
	f, err := os.OpenFile(filepath.Join(runDir(tag), "hook.log"),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, time.Now().Format("2006-01-02 15:04:05 ")+format+"\n", args...)
}
