package service

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"net/netip"
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shenaba/2s-ui/config"
	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/util/common"

	"github.com/sagernet/sing-box/common/tls"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/net"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

type ServerService struct{}

func (s *ServerService) GetStatus(request string) *map[string]interface{} {
	status := make(map[string]interface{}, 0)
	requests := strings.Split(request, ",")
	for _, req := range requests {
		switch req {
		case "cpu":
			status["cpu"] = s.GetCpuPercent()
		case "mem":
			status["mem"] = s.GetMemInfo()
		case "dsk":
			status["dsk"] = s.GetDiskInfo()
		case "dio":
			status["dio"] = s.GetDiskIO()
		case "swp":
			status["swp"] = s.GetSwapInfo()
		case "net":
			status["net"] = s.GetNetInfo()
		case "sys":
			status["sys"] = s.GetSystemInfo()
		case "pubip":
			status["pubip"] = s.GetPublicIP()
		case "sbd":
			status["sbd"] = s.GetSingboxInfo()
		case "db":
			status["db"] = s.GetDatabaseInfo()
		}
	}
	return &status
}

func (s *ServerService) GetCpuPercent() float64 {
	return firstCpuPercent(cpu.Percent(0, false))
}

// GetCpuPercentOver samples the CPU over a window of its own instead of since
// whenever anybody last asked.
//
// GetCpuPercent passes interval 0, which reads and then overwrites gopsutil's
// one process-wide baseline (cpu.lastCPUPercent). That is right for a live
// readout, and wrong for anything that compares the answer against a threshold:
// the hub broadcasts status every 2s to each open panel tab and the bot's
// /status samples it too, all through that same global, so a since-last-call
// reading is whatever interval those happened to leave behind -- a momentary
// burst then reads as sustained load. A positive interval makes gopsutil take
// both samples itself and touch no shared state, at the cost of blocking for d.
func (s *ServerService) GetCpuPercentOver(d time.Duration) float64 {
	return firstCpuPercent(cpu.Percent(d, false))
}

// firstCpuPercent unwraps a cpu.Percent result, reporting 0 when there is
// nothing to read.
//
// The empty-slice case is its own branch and not folded into the error one.
// gopsutil returns `make([]float64, len(t1)), nil` when both of its samples
// come back empty -- a nil error with nothing in it, which a bare percents[0]
// panics on. That takes the panel down rather than losing a reading, because
// this is called from the hub's 2s status broadcast and from inside the bot,
// neither of which recovers. Logging it as an error with a nil detail would
// also be the one line an operator has to diagnose from, and "failed: <nil>"
// says nothing.
func firstCpuPercent(percents []float64, err error) float64 {
	if err != nil {
		logger.Warning("get cpu percent failed:", err)
		return 0
	}
	if len(percents) == 0 {
		logger.Warning("get cpu percent returned no samples")
		return 0
	}
	return percents[0]
}

func (s *ServerService) GetMemInfo() map[string]interface{} {
	info := make(map[string]interface{}, 0)
	memInfo, err := mem.VirtualMemory()
	if err != nil {
		logger.Warning("get virtual memory failed:", err)
	} else {
		info["current"] = memInfo.Used
		info["total"] = memInfo.Total
	}
	return info
}

func (s *ServerService) GetDiskInfo() map[string]interface{} {
	info := make(map[string]interface{}, 0)
	diskInfo, err := disk.Usage("/")
	if err != nil {
		logger.Warning("get disk usage failed:", err)
	} else {
		info["current"] = diskInfo.Used
		info["total"] = diskInfo.Total
	}
	return info
}

func (s *ServerService) GetDiskIO() map[string]interface{} {
	info := make(map[string]interface{}, 0)
	ioStats, err := disk.IOCounters()
	if err != nil {
		logger.Warning("get disk io counters failed:", err)
	} else if len(ioStats) > 0 {
		infoR, infoW := uint64(0), uint64(0)
		for _, ioStat := range ioStats {
			infoR += ioStat.ReadBytes
			infoW += ioStat.WriteBytes
		}
		info["read"] = infoR
		info["write"] = infoW
	} else {
		logger.Warning("can not find disk io counters")
	}
	return info
}

func (s *ServerService) GetSwapInfo() map[string]interface{} {
	info := make(map[string]interface{}, 0)
	swapInfo, err := mem.SwapMemory()
	if err != nil {
		logger.Warning("get swap memory failed:", err)
	} else {
		info["current"] = swapInfo.Used
		info["total"] = swapInfo.Total
	}
	return info
}

func (s *ServerService) GetNetInfo() map[string]interface{} {
	info := make(map[string]interface{}, 0)
	ioStats, err := net.IOCounters(false)
	if err != nil {
		logger.Warning("get io counters failed:", err)
	} else if len(ioStats) > 0 {
		ioStat := ioStats[0]
		info["sent"] = ioStat.BytesSent
		info["recv"] = ioStat.BytesRecv
		info["psent"] = ioStat.PacketsSent
		info["precv"] = ioStat.PacketsRecv
	} else {
		logger.Warning("can not find io counters")
	}
	return info
}

// singboxVersion is resolved once from build info (compile-time constant).
var singboxVersion = func() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range info.Deps {
			if dep.Path == "github.com/sagernet/sing-box" {
				return dep.Version
			}
		}
	}
	return ""
}()

func (s *ServerService) GetSingboxInfo() map[string]interface{} {
	var rtm runtime.MemStats
	runtime.ReadMemStats(&rtm)
	// One GetInstance, then a nil check. Reading IsRunning and dereferencing
	// GetInstance separately let a stop land in between, and Box.Uptime reads
	// a field without a nil receiver guard -- so the panel's own status poll,
	// which the websocket hub runs every two seconds for every open tab, would
	// panic on any config save that restarted the core. The hub's status loop
	// is a bare goroutine with no recover, so that took the process down.
	box := corePtr.GetInstance()
	isRunning := box != nil
	uptime := uint32(0)
	if isRunning {
		uptime = box.Uptime()
	}
	return map[string]interface{}{
		"running": isRunning,
		// Without this the panel cannot tell a core that was stopped on
		// purpose from one that crashed -- both are running:false.
		"maintenance": maintenanceMode.Load(),
		"version":     singboxVersion,
		"stats": map[string]interface{}{
			"NumGoroutine": uint32(runtime.NumGoroutine()),
			"Alloc":        rtm.Alloc,
			"Uptime":       uptime,
		},
	}
}

func (s *ServerService) GetSystemInfo() map[string]interface{} {
	info := make(map[string]interface{}, 0)
	var rtm runtime.MemStats
	runtime.ReadMemStats(&rtm)

	info["appMem"] = rtm.Sys
	info["appThreads"] = uint32(runtime.NumGoroutine())
	cpuInfo, err := cpu.Info()
	if err == nil {
		info["cpuType"] = cpuInfo[0].ModelName
	}
	info["cpuCount"] = runtime.NumCPU()
	info["hostName"], _ = os.Hostname()
	info["appVersion"] = config.GetVersion()
	addrs := make([]string, 0)
	netInterfaces, _ := net.Interfaces()
	for i := 0; i < len(netInterfaces); i++ {
		if len(netInterfaces[i].Flags) > 2 && netInterfaces[i].Flags[0] == "up" && netInterfaces[i].Flags[1] != "loopback" {
			for _, address := range netInterfaces[i].Addrs {
				addrs = append(addrs, address.Addr)
			}
		}
	}
	info["ipv4"], info["ipv6"] = rankHostAddrs(addrs)
	info["bootTime"], _ = host.BootTime()

	return info
}

func (s *ServerService) GetLogs(count string, level string) []string {
	c, err := strconv.Atoi(count)
	if err != nil {
		c = 10
	}
	return logger.GetLogs(c, level)
}

// GenKeypair answers with the lines of a generated key, or an error. A failure
// is never reported as lines: every drawer that calls this splits the answer
// into its fields, so a message in them was saved as a key or a certificate.
func (s *ServerService) GenKeypair(keyType string, options string) ([]string, error) {
	switch keyType {
	case "ech":
		return s.generateECHKeyPair(options)
	case "tls":
		return s.generateTLSKeyPair(options)
	case "tls-client":
		return s.generateTLSClientKeyPair(options)
	case "reality":
		return s.generateRealityKeyPair()
	case "wireguard":
		return s.generateWireGuardKey(options)
	case "openvpn":
		return s.generateOpenVPNStaticKey()
	case "":
		return nil, common.NewErrorf("no keypair type given")
	}
	return nil, common.NewErrorf("unknown keypair type: %s", keyType)
}

// generateECHKeyPair refuses a public name that is not a domain rather than
// generating a config no client would use: Go's TLS client (pickECHConfig)
// skips any ECH config whose public_name fails this same check, and the drawers
// used to send the literal string '' when the server name was empty.
func (s *ServerService) generateECHKeyPair(serverName string) ([]string, error) {
	// A pasted name often carries a stray space, which no domain contains.
	serverName = strings.TrimSpace(serverName)
	if !validECHPublicName(serverName) {
		return nil, common.NewErrorf("ECH needs the SNI (server name) to be a domain such as example.com, got %q: clients skip a config whose public name is not one", serverName)
	}
	configPem, keyPem, err := tls.ECHKeygenDefault(serverName)
	if err != nil {
		return nil, common.NewErrorf("failed to generate ECH keypair: %v", err)
	}
	return append(strings.Split(configPem, "\n"), strings.Split(keyPem, "\n")...), nil
}

// validECHPublicName is crypto/tls's validDNSName, the test pickECHConfig puts
// a config's public_name to: at least two labels, letters, digits and inner
// hyphens only. It is unexported there, so it is copied rather than called.
func validECHPublicName(name string) bool {
	if len(name) > 253 {
		return false
	}
	labels := strings.Split(name, ".")
	if len(labels) <= 1 {
		return false
	}
	for _, label := range labels {
		if len(label) == 0 {
			return false
		}
		for i, r := range label {
			if r == '-' && (i == 0 || i == len(label)-1) {
				return false
			}
			if (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && r != '-' {
				return false
			}
		}
	}
	return true
}

// generateTLSKeyPair issues a self-signed certificate for serverName, which is
// its only name: an empty one made a certificate valid for no name at all, and
// one with a stray space a certificate no hostname check could ever match.
func (s *ServerService) generateTLSKeyPair(serverName string) ([]string, error) {
	serverName = strings.TrimSpace(serverName)
	if serverName == "" {
		return nil, common.NewErrorf("set the SNI (server name) first: the certificate is issued for it")
	}
	privateKeyPem, publicKeyPem, err := tls.GenerateCertificate(nil, nil, time.Now, serverName, time.Now().AddDate(0, 12, 0))
	if err != nil {
		return nil, common.NewErrorf("failed to generate TLS keypair: %v", err)
	}
	return append(strings.Split(string(privateKeyPem), "\n"), strings.Split(string(publicKeyPem), "\n")...), nil
}

// generateTLSClientKeyPair is generateTLSKeyPair for the other end: a
// self-signed certificate an OpenConnect or OpenVPN endpoint presents to its
// server. sing-box's GenerateCertificate marks its output for server auth and
// puts the name in the SANs, which a server checking client certificates
// rejects, so this builds the same RSA-2048 shape marked for client auth. The
// server has to trust it explicitly, as it would any self-signed one. Same
// output as the server generator: the key's PEM lines, then the certificate's.
func (s *ServerService) generateTLSClientKeyPair(commonName string) ([]string, error) {
	fail := func(err error) ([]string, error) {
		return nil, common.NewErrorf("failed to generate TLS client keypair: %v", err)
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return fail(err)
	}
	serialNumber, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return fail(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber:          serialNumber,
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(0, 12, 0),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		Subject:               pkix.Name{CommonName: commonName},
	}
	certificateDer, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		return fail(err)
	}
	keyDer, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return fail(err)
	}
	keyPem := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDer})
	certificatePem := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificateDer})
	return append(strings.Split(string(keyPem), "\n"), strings.Split(string(certificatePem), "\n")...), nil
}

// generateOpenVPNStaticKey produces what `openvpn --genkey secret` writes:
// 256 random bytes as hex between OpenVPN's own markers, 32 characters to a
// line.
//
// static_key mode takes one of these rather than a PEM, and both ends of the
// tunnel have to carry the same one. Without this the operator had to go and
// run openvpn on the host to get a file to point static_key_path at, which is
// not something a panel should send anyone to a shell for.
func (s *ServerService) generateOpenVPNStaticKey() ([]string, error) {
	material := make([]byte, 256)
	if _, err := rand.Read(material); err != nil {
		return nil, common.NewErrorf("failed to generate OpenVPN static key: %v", err)
	}
	encoded := hex.EncodeToString(material)

	lines := []string{
		"#",
		"# 2048 bit OpenVPN static key",
		"#",
		"-----BEGIN OpenVPN Static key V1-----",
	}
	for offset := 0; offset < len(encoded); offset += 32 {
		lines = append(lines, encoded[offset:offset+32])
	}
	return append(lines, "-----END OpenVPN Static key V1-----"), nil
}

func (s *ServerService) generateRealityKeyPair() ([]string, error) {
	privateKey, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		return nil, common.NewErrorf("failed to generate Reality keypair: %v", err)
	}
	publicKey := privateKey.PublicKey()
	return []string{"PrivateKey: " + base64.RawURLEncoding.EncodeToString(privateKey[:]), "PublicKey: " + base64.RawURLEncoding.EncodeToString(publicKey[:])}, nil
}

// generateWireGuardKey derives the public key of pk, or makes a new pair when pk
// is empty. A pk that does not parse is an error rather than the zero key's
// public half, which the endpoint drawer would have saved as the public key.
func (s *ServerService) generateWireGuardKey(pk string) ([]string, error) {
	if len(pk) > 0 {
		key, err := wgtypes.ParseKey(pk)
		if err != nil {
			return nil, common.NewErrorf("failed to parse wireguard key: %v", err)
		}
		return []string{key.PublicKey().String()}, nil
	}
	wgKeys, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		return nil, common.NewErrorf("failed to generate wireguard keypair: %v", err)
	}
	return []string{"PrivateKey: " + wgKeys.String(), "PublicKey: " + wgKeys.PublicKey().String()}, nil
}

func (s *ServerService) GetDatabaseInfo() map[string]int64 {
	info := make(map[string]int64, 0)
	db := database.GetDB()
	if db == nil {
		return nil
	}

	var clientsCount, inboundsCount, outboundsCount, servicesCount, endpointsCount, clientUp, clientDown int64

	db.Model(&model.Client{}).Count(&clientsCount)
	db.Model(&model.Inbound{}).Count(&inboundsCount)
	db.Model(&model.Outbound{}).Count(&outboundsCount)
	db.Model(&model.Service{}).Count(&servicesCount)
	db.Model(&model.Endpoint{}).Count(&endpointsCount)
	db.Model(&model.Client{}).Select("COALESCE(SUM(up+total_up),0)").Scan(&clientUp)
	db.Model(&model.Client{}).Select("COALESCE(SUM(down+total_down),0)").Scan(&clientDown)

	info["clients"] = clientsCount
	info["inbounds"] = inboundsCount
	info["outbounds"] = outboundsCount
	info["services"] = servicesCount
	info["endpoints"] = endpointsCount
	info["clientUp"] = clientUp
	info["clientDown"] = clientDown

	return info
}

// nonPublicV4 are ranges that, like a private address, nobody reaches from the
// internet, but that netip.Addr.IsPrivate does not count: RFC 6598 shared
// address space (CGNAT), and RFC 2544 benchmarking, which is where fake-IP TUN
// interfaces (Clash/mihomo's default 198.18.0.1/16) put themselves.
var nonPublicV4 = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("198.18.0.0/15"),
}

// rankHostAddrs splits interface addresses ("addr/len", as gopsutil gives them)
// into IPv4 and IPv6, each ordered so that the first entry is the one worth
// showing: a public address before a private, CGNAT, fake-IP or ULA one, and
// those before anything else. The home page shows only the first, and in
// interface order that was as likely to be a Docker bridge (172.17.0.1) or a
// ULA as the address the host is reached on (#345). Order is otherwise kept.
// IPv6 link-local addresses are left out, as they always were; so is anything
// that does not parse, or is loopback, unspecified or multicast. A v4-mapped
// address is listed as IPv4, in IPv4 spelling.
func rankHostAddrs(addrs []string) (ipv4 []string, ipv6 []string) {
	type ranked struct {
		s    string
		rank int
	}
	var v4, v6 []ranked
	for _, a := range addrs {
		var ip netip.Addr
		bits := -1
		if p, err := netip.ParsePrefix(a); err == nil {
			ip, bits = p.Addr(), p.Bits()
		} else if ip, err = netip.ParseAddr(a); err != nil {
			continue
		}
		if ip.Is4In6() {
			// Listed as the IPv4 it is, so the IPv4 row does not read
			// "::ffff:a.b.c.d"; its prefix length counted in IPv4 bits.
			ip = ip.Unmap()
			if bits >= 96 {
				a = netip.PrefixFrom(ip, bits-96).String()
			} else {
				a = ip.String()
			}
		}
		if ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() {
			continue
		}
		if ip.Is6() && ip.IsLinkLocalUnicast() {
			continue
		}
		rank := 2
		switch {
		case ip.IsPrivate() || slices.ContainsFunc(nonPublicV4, func(p netip.Prefix) bool { return p.Contains(ip) }):
			rank = 1
		case ip.IsGlobalUnicast():
			rank = 0
		}
		if ip.Is4() {
			v4 = append(v4, ranked{a, rank})
		} else {
			v6 = append(v6, ranked{a, rank})
		}
	}
	byRank := func(a, b ranked) int { return a.rank - b.rank }
	slices.SortStableFunc(v4, byRank)
	slices.SortStableFunc(v6, byRank)
	ipv4 = make([]string, 0, len(v4))
	for _, r := range v4 {
		ipv4 = append(ipv4, r.s)
	}
	ipv6 = make([]string, 0, len(v6))
	for _, r := range v6 {
		ipv6 = append(ipv6, r.s)
	}
	return ipv4, ipv6
}
