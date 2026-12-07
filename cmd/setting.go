package cmd

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/shenaba/2s-ui/config"
	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/service"
	"github.com/shenaba/2s-ui/util"

	"github.com/shirou/gopsutil/v4/net"
)

// resetSetting puts every setting back to its default.
//
// Asked for the same reason as the admin reset, and this one is arguably
// worse: the panel port, path and TLS settings go with it, so the operator
// can lose the address they were about to reconnect on.
func resetSetting(assumeYes bool) {
	if !assumeYes {
		fmt.Println("This resets every setting to its default, including the panel port, path and certificates.")
		fmt.Println("The address you reach the panel on will change.")
		if !confirm("Type y to continue: ") {
			fmt.Println("cancelled")
			return
		}
	}

	err := database.InitDB(config.GetDBPath())
	if err != nil {
		fmt.Println(err)
		return
	}

	settingService := service.SettingService{}
	err = settingService.ResetSettings()
	if err != nil {
		fmt.Println("reset setting failed:", err)
	} else {
		fmt.Println("reset setting success")
	}
}

// updateSetting applies the flags it is given and reports whether all of them
// took: a script setting a port or a certificate has only the exit status to
// tell a refused change from a stored one.
func updateSetting(port int, path string, certFile string, keyFile string, clearCert bool, subPort int, subPath string) bool {
	err := database.InitDB(config.GetDBPath())
	if err != nil {
		fmt.Println(err)
		return false
	}
	ok := true

	settingService := service.SettingService{}

	if port > 0 {
		err := settingService.SetPort(port)
		if err != nil {
			fmt.Println("set port failed:", err)
			ok = false
		} else {
			fmt.Println("set port success")
		}
	}
	if path != "" {
		err := settingService.SetWebPath(path)
		if err != nil {
			fmt.Println("set path failed:", err)
			ok = false
		} else {
			fmt.Println("set path success")
		}
	}
	if !updateWebCert(&settingService, certFile, keyFile, clearCert) {
		ok = false
	}
	if subPort > 0 {
		err := settingService.SetSubPort(subPort)
		if err != nil {
			fmt.Println("set sub port failed:", err)
			ok = false
		} else {
			fmt.Println("set sub port success")
		}
	}
	if subPath != "" {
		err := settingService.SetSubPath(subPath)
		if err != nil {
			fmt.Println("set sub path failed:", err)
			ok = false
		} else {
			fmt.Println("set sub path success")
		}
	}
	return ok
}

// updateWebCert applies -certFile/-keyFile/-clearCert through SetWebCert and
// ClearWebCert, which keep the stored pair one web.go can start on.
// -clearCert is the way back to HTTP when a certificate locks the panel out.
// It reports false when a change was asked for and refused.
func updateWebCert(settingService *service.SettingService, certFile, keyFile string, clearCert bool) bool {
	if !clearCert && certFile == "" && keyFile == "" {
		return true
	}
	switch {
	case clearCert && (certFile != "" || keyFile != ""):
		fmt.Println("set cert failed: -clearCert cannot be combined with -certFile or -keyFile")
		return false
	case clearCert:
		if err := settingService.ClearWebCert(); err != nil {
			fmt.Println("clear cert failed:", err)
			return false
		}
		fmt.Println("clear cert success: the panel serves HTTP after a restart")
	default:
		if err := settingService.SetWebCert(certFile, keyFile); err != nil {
			fmt.Println("set cert failed:", err)
			return false
		}
		fmt.Println("set cert success: the panel uses it after a restart")
	}
	// The pair is stored either way, but a reverse proxy or ACME means no
	// restart reads it -- say so rather than let "success" promise HTTP/HTTPS.
	if reason, err := settingService.WebCertPairIgnored(); err == nil && reason != "" {
		fmt.Println("note: the panel does not read the certificate paths while", reason+";")
		fmt.Println("      this change takes effect only once that is switched off in the panel settings.")
	}
	return true
}

func showSetting() {
	err := database.InitDB(config.GetDBPath())
	if err != nil {
		fmt.Println(err)
		return
	}
	settingService := service.SettingService{}
	allSetting, err := settingService.GetAllSetting()
	if err != nil {
		fmt.Println("get current port failed,error info:", err)
	}
	fmt.Println("Current panel settings:")
	fmt.Println("\tPanel port:\t", (*allSetting)["webPort"])
	fmt.Println("\tPanel path:\t", (*allSetting)["webPath"])
	if (*allSetting)["webListen"] != "" {
		fmt.Println("\tPanel IP:\t", (*allSetting)["webListen"])
	}
	if (*allSetting)["webDomain"] != "" {
		fmt.Println("\tPanel Domain:\t", (*allSetting)["webDomain"])
	}
	if (*allSetting)["webCertFile"] != "" {
		fmt.Println("\tPanel Cert:\t", (*allSetting)["webCertFile"])
	}
	if (*allSetting)["webKeyFile"] != "" {
		fmt.Println("\tPanel Key:\t", (*allSetting)["webKeyFile"])
	}
	if (*allSetting)["webURI"] != "" {
		fmt.Println("\tPanel URI:\t", (*allSetting)["webURI"])
	}
	fmt.Println()
	fmt.Println("Current subscription settings:")
	fmt.Println("\tSub port:\t", (*allSetting)["subPort"])
	fmt.Println("\tSub path:\t", (*allSetting)["subPath"])
	if (*allSetting)["subListen"] != "" {
		fmt.Println("\tSub IP:\t", (*allSetting)["subListen"])
	}
	if (*allSetting)["subDomain"] != "" {
		fmt.Println("\tSub Domain:\t", (*allSetting)["subDomain"])
	}
	if (*allSetting)["subURI"] != "" {
		fmt.Println("\tSub URI:\t", (*allSetting)["subURI"])
	}
}

// getPublicIP 同时查询 IPv4 与 IPv6(util.LookupPublicIP 会校验答案的协议族与
// 是否公网),有 IPv4 用 IPv4,否则用 IPv6,都没有返回 ""。两族并发、共用一个
// 5s 期限:出站被屏蔽的主机上最多等 5s,而不是先等完 IPv4 再等 IPv6。
func getPublicIP() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var found [2]string
	var wg sync.WaitGroup
	for i, family := range []int{4, 6} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if addr, err := util.LookupPublicIP(ctx, family, util.PublicIPServices); err == nil {
				found[i] = addr.String()
			}
		}()
	}
	wg.Wait()
	if found[0] != "" {
		return found[0]
	}
	return found[1]
}

// 公网 IP 查询要走外网(两族并发,共 5s 期限),面板与订阅都可能用到,只查一次。
var (
	publicIPOnce   sync.Once
	publicIPCached string
)

func cachedPublicIP() string {
	publicIPOnce.Do(func() { publicIPCached = getPublicIP() })
	return publicIPCached
}

// printAddresses 按「显式 URI → 域名 → 监听 IP → 枚举本机网卡 + 公网 IP」的顺序
// 打印一组可访问地址,缩进一级挂在调用方打印的标题下。
// 面板与订阅的推断规则完全相同,区别只在取哪组设置,故共用此函数。
func printAddresses(uri, domain, listen, path string, port int, tls bool) {
	// 手工设置的对外地址优先,不再推断:反代终结 TLS 时,服务自身的协议/端口跟对外
	// 地址无关,推断必然是错的。与前端 restartApp、GetFinalSubURI 的取值顺序一致。
	if uri != "" {
		fmt.Println("  " + uri)
		return
	}
	proto := "http://"
	if tls {
		proto = "https://"
	}
	portText := fmt.Sprintf(":%d", port)
	if (port == 443 && tls) || (port == 80 && !tls) {
		portText = ""
	}
	// 域名和监听地址都是设置里的原始输入,IPv6 字面量不带方括号,直接拼进 URL 会让
	// 端口被当成又一段 hextet。与下面枚举网卡时手工补的方括号是同一件事。
	if domain != "" {
		fmt.Println("  " + proto + util.HostForURI(domain) + portText + path)
		return
	}
	if listen != "" {
		fmt.Println("  " + proto + util.HostForURI(listen) + portText + path)
		return
	}
	fmt.Println("  Local address:")
	netInterfaces, _ := net.Interfaces()
	for i := 0; i < len(netInterfaces); i++ {
		if len(netInterfaces[i].Flags) > 2 && netInterfaces[i].Flags[0] == "up" && netInterfaces[i].Flags[1] != "loopback" {
			addrs := netInterfaces[i].Addrs
			for _, address := range addrs {
				IP := strings.Split(address.Addr, "/")[0]
				if strings.Contains(address.Addr, ".") {
					fmt.Println("    " + proto + IP + portText + path)
				} else if !strings.HasPrefix(address.Addr, "fe80::") {
					fmt.Println("    " + proto + "[" + IP + "]" + portText + path)
				}
			}
		}
	}
	if pubIP := cachedPublicIP(); pubIP != "" {
		fmt.Println("  Global address:")
		fmt.Println("    " + proto + util.HostForURI(pubIP) + portText + path)
	}
}

func getPanelURI() {
	err := database.InitDB(config.GetDBPath())
	if err != nil {
		fmt.Println(err)
		return
	}
	settingService := service.SettingService{}

	webURI, _ := settingService.GetWebURI()
	webDomain, _ := settingService.GetWebDomain()
	webListen, _ := settingService.GetListen()
	webPath, _ := settingService.GetWebPath()
	webPort, _ := settingService.GetPort()
	webCert, _ := settingService.GetCertFile()
	webKey, _ := settingService.GetKeyFile()
	webCertMode, _ := settingService.GetWebCertMode()
	webNginx, _ := settingService.GetWebNginx()

	fmt.Println("Panel:")
	// 反代模式下没设对外地址,推断出来的是面板自身的内网地址,不是用户该访问的
	if webNginx && webURI == "" {
		fmt.Println("  Note: TLS is terminated by a reverse proxy, so the address below is")
		fmt.Println("        the panel's own, not the public one. Set \"Panel URI\" in the")
		fmt.Println("        panel settings to have this command report the public address.")
	}
	// TLS 判定对齐 web.go 的实际分支【优先级】:webNginx 最先短路,面板只跑 HTTP、
	// 根本不看证书字段;其后才是 acme 模式,或证书/私钥任一非空即尝试 TLS(而非要求
	// 两者都填——只填一个是坏配置,服务端会直接报错,不该在这里显示成 http)。
	// 漏掉 webNginx 这一层会真出错:反代模式下前端把证书路径输入框隐藏了,用户没途径
	// 清掉旧值,于是残留路径会让这里报 https,而面板实际在跑 http。
	printAddresses(webURI, webDomain, webListen, webPath, webPort,
		!webNginx && (webCertMode == "acme" || webCert != "" || webKey != ""))

	subURI, _ := settingService.GetSubURI()
	subDomain, _ := settingService.GetSubDomain()
	subListen, _ := settingService.GetSubListen()
	subPath, _ := settingService.GetSubPath()
	subPort, _ := settingService.GetSubPort()
	subCert, _ := settingService.GetSubCertFile()
	subKey, _ := settingService.GetSubKeyFile()
	subCertMode, _ := settingService.GetSubCertMode()
	subNginx, _ := settingService.GetSubNginx()

	fmt.Println()
	fmt.Println("Subscription:")
	// 反代模式下同面板侧:推断出的是订阅自身的内网地址,不是发给客户端的那个
	if subNginx && subURI == "" {
		fmt.Println("  Note: TLS is terminated by a reverse proxy, so the address below is")
		fmt.Println("        the sub server's own, not the public one. Set \"Sub URI\" in the")
		fmt.Println("        panel settings to have this command report the public address.")
	}
	// 同上,对齐 sub.go 的判定【优先级】:subNginx 最先短路,订阅只跑明文 HTTP
	printAddresses(subURI, subDomain, subListen, subPath, subPort,
		!subNginx && (subCertMode == "acme" || subCert != "" || subKey != ""))
}
