package service

import (
	"encoding/json"
	"net/netip"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/shenaba/2s-ui/config"
	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/service/notify"
	"github.com/shenaba/2s-ui/util"
	"github.com/shenaba/2s-ui/util/common"

	"github.com/robfig/cron/v3"
	"gorm.io/gorm"
)

// CronParser accepts standard 5-field cron, optional leading seconds (6-field)
// and descriptors (@daily, @weekly, @every 10s, ...). Shared by the cron engine
// and by everything that parses a user-provided spec, so a spec Save accepts is
// exactly one the scheduler can run.
var CronParser = cron.NewParser(
	cron.SecondOptional | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor,
)

// Legacy fallback for an existing or restored database without a saved config.
const defaultConfig = `{
  "log": {
    "level": "info"
  },
  "dns": {
    "servers": [],
    "rules": []
  },
  "route": {
    "rules": [
		  {
        "action": "sniff"
      },
      {
        "protocol": [
          "dns"
        ],
        "action": "hijack-dns"
      }
    ]
  },
  "experimental": {}
}`

// protectedSettings never travel over the settings endpoint, in either
// direction.
//
// secret keys the session cookie store, config is the sing-box base config that
// the "config" object owns (and which restarts the core when it changes), and
// version, globalResetLast and globalResetArmed are bookkeeping the panel
// advances itself. installId is a per-install random value the panel derives
// schedules from (GetInstallId); rewriting it would only move them.
var protectedSettings = map[string]bool{
	"secret":               true,
	"installId":            true,
	"config":               true,
	routingRowsKey:         true,
	"version":              true,
	"globalResetLast":      true,
	"globalResetArmed":     true,
	"migratedReplicaLinks": true,
	"migratedRealityMLKEM": true,
	// Only the corresponding database migrations may set these flags.
	database.MigratedClientOrderKey:       true,
	database.MigratedRuleActionOptionsKey: true,
	database.MigratedRemovedServicesKey:   true,
	database.RoutingDefaultsProfileKey:    true,
	// Not seeded with the others, but GetAllSetting reads the whole table, so
	// the row reaches the settings form as soon as the switch has been used
	// once -- and the form posts back what it was given. maintenance has an
	// action of its own that stops or starts the core alongside writing the
	// row, so a write arriving through the settings endpoint would leave the
	// two disagreeing.
	maintenanceKey: true,
	// The downloaded package lists (excludePkg.go). Only the refresh worker
	// writes it, and at up to a few MB it has no business in the settings form.
	excludePkgCacheKey: true,
}

var defaultValueMap = map[string]string{
	"webListen":          "",
	"webDomain":          "",
	"webPort":            "2095",
	"secret":             common.Random(32),
	"installId":          common.Random(16),
	"webCertFile":        "",
	"webKeyFile":         "",
	"webCertMode":        "",
	"webNginx":           "",
	"webTrustedProxies":  "",
	"proxyProtoTrusted":  "",
	"xffTrustedCDN":      cdnCloudflare,
	"webAcmeMethod":      "auto",
	"webAcmeEmail":       "",
	"webPath":            "/app/",
	"webURI":             "",
	"sessionMaxAge":      "0",
	"loginMaxFailures":   "5",
	"loginFailWindow":    "5",
	"loginBanDuration":   "15",
	"trafficAge":         "30",
	accessHistoryKey:     "false",
	accessDiskKey:        "false",
	changesLogKey:        "true",
	changesAgeKey:        "0",
	"statsBucketSeconds": "60",
	"timeLocation":       "Asia/Tehran",
	"subListen":          "",
	"subPort":            "2096",
	"subPath":            "/sub/",
	"subDomain":          "",
	"subCertFile":        "",
	"subKeyFile":         "",
	"subCertMode":        "",
	"subNginx":           "",
	"subAcmeEmail":       "",
	"subUpdates":         "12",
	"subEncode":          "true",
	"subRemarkPrefix":    "true",
	"subShowInfo":        "false",
	"subURI":             "",
	"subJsonExt":         "",
	"subJsonNoDefGrp":    "false",
	"subClashExt":        "",
	"subClashNoDefGrp":   "false",
	"subClashSprtAll":    "false",
	"subClashUdp":        "false",
	"subRealityMLKEM":    "true",
	"subCustomHeaders":   "",
	"globalReset":        "",
	"globalResetLast":    "0",
	"globalResetArmed":   "",
	"config":             defaultConfig,
	"version":            config.GetVersion(),

	// Notifications. notifyEvents is a comma-separated list of notify.Kind
	// values -- the kinds themselves are documented in service/notify/event.go,
	// and renaming one there silently turns it off for everyone who had it on.
	//
	// The default set covers what an operator cannot find out any other way
	// without watching the panel: a node or the core going down, a client
	// running out, and someone getting locked out of the login. Successful
	// logins are on too, because a sign-in the operator did not perform is the
	// single most useful thing this can tell them. The chatty ones (every
	// individual failed login, CPU and memory thresholds) are off by default.
	"notifyEnable":       "false",
	"notifyProxy":        "",
	"notifyLang":         "en",
	"notifyEvents":       "node.down,node.up,core.crash,core.up,client.depleted,client.expiring,inbound.depleted,cert.failed,login.success,login.banned",
	"notifyExpireDays":   "3",
	"notifyVolumeGB":     "5",
	"notifyCpu":          "80",
	"notifyMemory":       "80",
	"notifyNodeFlap":     "3",
	"notifyTgToken":      "",
	"notifyTgChatId":     "",
	"notifyTgApiServer":  "",
	"notifyWebhookUrl":   "",
	"notifySmtpHost":     "",
	"notifySmtpPort":     "587",
	"notifySmtpUser":     "",
	"notifySmtpPass":     "",
	"notifySmtpFrom":     "",
	"notifySmtpTo":       "",
	"notifySmtpSecurity": "starttls",
	"notifyBackup":       "false",
	"notifyReport":       "",
	// What the outbound probe fetches through each outbound. A 204 endpoint on
	// purpose: it is the cheapest possible answer, and this runs once per
	// outbound per pass.
	"notifyOutboundUrl": "https://www.gstatic.com/generate_204",
	// Every notify* key the code reads must have a default here: notifySettings
	// seeds its map from this one and ignores DB rows for keys it does not know,
	// so a missing entry reads as the zero value forever -- and Save's UPDATE
	// touches no row, which means the settings page cannot store it either.
	"notifyBotEnable": "false",
	// Minutes a client must be gone before it counts as offline -- and so
	// before its next appearance is announced. See service/presence.go.
	"notifyPresenceGrace": "5",
	// JSON subscription package lists (excludePkg.go): one URL per line, and
	// the days between downloads of each, 0 for manual only.
	excludePkgURLsKey:     "",
	excludePkgIntervalKey: "1",
}

// notifySecrets are the notification settings that must never be read back out
// of the panel, following the same rule as `secret`. Both are write-only in the
// UI: GetAllSetting strips them and reports a has* boolean instead, and Save
// skips them when they arrive empty so a plain save cannot wipe one.
var notifySecrets = []string{"notifyTgToken", "notifySmtpPass"}

type SettingService struct {
	preview map[string]string
}

// PreviewPanelSettings reads the staged address without switching the live pool.
func PreviewPanelSettings(values map[string]string) SettingService {
	return SettingService{preview: values}
}

func (s *SettingService) GetAllSetting() (*map[string]string, error) {
	db := database.GetDB()
	settings := make([]*model.Setting, 0)
	err := db.Model(model.Setting{}).Find(&settings).Error
	if err != nil {
		return nil, err
	}
	allSetting := map[string]string{}

	for _, setting := range settings {
		allSetting[setting.Key] = setting.Value
	}

	for key, defaultValue := range defaultValueMap {
		if _, exists := allSetting[key]; !exists {
			// These controls have read-time defaults and a transactional
			// insert-on-write. A settings GET must not race a first save by
			// seeding the old default over the new operator choice.
			if key == changesLogKey || key == changesAgeKey || key == accessHistoryKey || key == accessDiskKey {
				allSetting[key] = defaultValue
				continue
			}
			if key == "config" {
				defaultValue = routingConfigDefault(allSetting[database.RoutingDefaultsProfileKey])
			}
			err = s.saveSetting(key, defaultValue)
			if err != nil {
				return nil, err
			}
			allSetting[key] = defaultValue
		}
	}

	for key := range protectedSettings {
		delete(allSetting, key)
	}

	// Notification credentials go the same way, but silently dropping them
	// would leave the settings page showing an empty field, which reads as "not
	// configured" and invites the operator to retype a token they still have.
	// Report whether one is set instead.
	for _, key := range notifySecrets {
		if allSetting[key] != "" {
			allSetting[hasKey(key)] = "true"
		}
		delete(allSetting, key)
	}

	// The event kinds the settings page offers, in notify.AllKinds' order.
	// Computed, never stored: the page used to carry its own copy of these
	// thirteen strings, so adding a Kind meant editing both sides and only the
	// Go one was checked by anything. Sent as a list rather than a schema
	// because that is all the page needs -- it derives each toggle's label from
	// the value (node.down -> setting.notifyKindNodeDown).
	allSetting[notifyKindsKey] = notifyKindsValue()

	return &allSetting, nil
}

// notifyKindsKey is the computed entry above. It has no row in the settings
// table, and the form posts back everything it was handed, so Save drops it the
// same way it drops the has* flags.
const notifyKindsKey = "notifyKindsAll"

func notifyKindsValue() string {
	names := make([]string, 0, len(notify.AllKinds))
	for _, kind := range notify.AllKinds {
		names = append(names, string(kind))
	}
	return strings.Join(names, ",")
}

// hasKey is the companion flag for a write-only setting: notifyTgToken ->
// hasNotifyTgToken.
func hasKey(key string) string {
	if key == "" {
		return ""
	}
	return "has" + strings.ToUpper(key[:1]) + key[1:]
}

func (s *SettingService) ResetSettings() error {
	db := database.GetDB()
	// Clients survive a settings reset. Re-running their one-time sort on
	// the next start would discard every priority set since the upgrade.
	return db.Transaction(func(tx *gorm.DB) error {
		if err := clearRouting(tx); err != nil {
			return err
		}
		return tx.Where("key NOT IN ?", []string{
			database.MigratedClientOrderKey, database.RoutingDefaultsProfileKey,
		}).Delete(model.Setting{}).Error
	})
}

func (s *SettingService) getSetting(key string) (*model.Setting, error) {
	db := database.GetDB()
	setting := &model.Setting{}
	err := db.Model(model.Setting{}).Where("key = ?", key).First(setting).Error
	if err != nil {
		return nil, err
	}
	return setting, nil
}

func (s *SettingService) getString(key string) (string, error) {
	if s.preview != nil {
		if v, ok := s.preview[key]; ok {
			return v, nil
		}
		return defaultValueMap[key], nil
	}
	setting, err := s.getSetting(key)
	if database.IsNotFound(err) {
		value, ok := defaultValueMap[key]
		if !ok {
			return "", common.NewErrorf("key <%v> not in defaultValueMap", key)
		}
		return value, nil
	} else if err != nil {
		return "", err
	}
	return setting.Value, nil
}

// getBools reads several boolean settings in one query rather than one SELECT
// each. Missing rows fall back to defaultValueMap exactly as getString does;
// an unparseable stored value yields false for that key without failing the
// others, since a malformed toggle should not take a whole page down.
func (s *SettingService) getBools(keys ...string) (map[string]bool, error) {
	var rows []model.Setting
	if err := database.GetDB().Model(model.Setting{}).Where("key in ?", keys).Find(&rows).Error; err != nil {
		return nil, err
	}
	stored := make(map[string]string, len(rows))
	for _, row := range rows {
		stored[row.Key] = row.Value
	}

	out := make(map[string]bool, len(keys))
	for _, key := range keys {
		value, ok := stored[key]
		if !ok {
			if value, ok = defaultValueMap[key]; !ok {
				return nil, common.NewErrorf("key <%v> not in defaultValueMap", key)
			}
		}
		out[key], _ = strconv.ParseBool(value)
	}
	return out, nil
}

func (s *SettingService) saveSetting(key string, value string) error {
	setting, err := s.getSetting(key)
	db := database.GetDB()
	if database.IsNotFound(err) {
		return db.Create(&model.Setting{
			Key:   key,
			Value: value,
		}).Error
	} else if err != nil {
		return err
	}
	setting.Key = key
	setting.Value = value
	return db.Save(setting).Error
}

func (s *SettingService) setString(key string, value string) error {
	return s.saveSetting(key, value)
}

func (s *SettingService) getBool(key string) (bool, error) {
	str, err := s.getString(key)
	if err != nil {
		return false, err
	}
	return strconv.ParseBool(str)
}

// func (s *SettingService) setBool(key string, value bool) error {
// 	return s.setString(key, strconv.FormatBool(value))
// }

func (s *SettingService) getInt(key string) (int, error) {
	str, err := s.getString(key)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(str)
}

func (s *SettingService) setInt(key string, value int) error {
	return s.setString(key, strconv.Itoa(value))
}
func (s *SettingService) GetListen() (string, error) {
	return s.getString("webListen")
}

func (s *SettingService) GetWebDomain() (string, error) {
	return s.getString("webDomain")
}

func (s *SettingService) GetPort() (int, error) {
	return s.getInt("webPort")
}

func (s *SettingService) SetPort(port int) error {
	return s.setInt("webPort", port)
}

func (s *SettingService) GetCertFile() (string, error) {
	return s.getString("webCertFile")
}

func (s *SettingService) GetKeyFile() (string, error) {
	return s.getString("webKeyFile")
}

func (s *SettingService) GetWebCertMode() (string, error) {
	return s.getString("webCertMode")
}

func (s *SettingService) GetWebNginx() (bool, error) {
	// 空字符串表示"尚未设置/未部署",安全地按 false 处理(避免 ParseBool("") 报错)。
	// 读失败则必须传出去、不能一样塌成 false:那会让启动时的对账把「读不出来」当成
	// 「用户关掉了」,删掉正在服务的 443 入口(详见 ProxyVhostSpecs)。
	v, err := s.getString("webNginx")
	if err != nil {
		return false, err
	}
	if v == "" {
		return false, nil
	}
	return strconv.ParseBool(v)
}

// GetWebTrustedProxies returns the peers that are allowed to speak for a
// caller through X-Forwarded-For. This is independent of webNginx: operators
// using their own nginx, Caddy, tunnel or load balancer still need correct
// source addresses without asking the panel to manage that proxy.
func (s *SettingService) GetWebTrustedProxies() ([]netip.Prefix, error) {
	raw, err := s.getString("webTrustedProxies")
	if err != nil {
		return nil, err
	}
	return parseTrustedProxies(raw)
}

// parseProxyProtoFronts is a proxyProtoTrusted value as the core may use it --
// the fronts beyond this host that a PROXY-enabled inbound reads headers from
// (#260), a Docker bridge's gateway, an nginx on another machine. Kept apart
// from webTrustedProxies: that one lets a peer speak for a panel login, this
// one for every proxy client. It is parsed, and held to checkProxyProtoFronts'
// breadth: Save checks the same, but
// a value can arrive without a save -- an imported database, a row written by
// hand -- and one that slipped past would trust the whole internet.
func parseProxyProtoFronts(raw string) ([]netip.Prefix, error) {
	prefixes, err := parseProxyProtoTrusted(raw)
	if err != nil {
		return nil, err
	}
	if err = checkProxyProtoFronts(prefixes); err != nil {
		return nil, err
	}
	return prefixes, nil
}

// parseTrustedProxies reads webTrustedProxies as it always has. A v4-mapped
// prefix stays one, and so matches nothing (client addresses are unmapped
// before they are matched): turning a stored one into the IPv4 range it
// names would make an entry that never trusted anyone -- ::ffff:0:0/96 is
// 0.0.0.0/0 -- trust peers to speak for panel logins on upgrade.
func parseTrustedProxies(raw string) ([]netip.Prefix, error) {
	return parsePrefixes(raw, false)
}

// parseProxyProtoTrusted reads proxyProtoTrusted, which is new with it and
// has nothing stored to keep inert: a v4-mapped prefix, as a dual-stack
// socket shows a front's address, is taken as the IPv4 range it names, and
// checkProxyProtoFronts then holds it to the same breadth as any other.
func parseProxyProtoTrusted(raw string) ([]netip.Prefix, error) {
	return parsePrefixes(raw, true)
}

func parsePrefixes(raw string, unmap4in6 bool) ([]netip.Prefix, error) {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || unicode.IsSpace(r)
	})
	prefixes := make([]netip.Prefix, 0, len(parts))
	for _, part := range parts {
		prefix, err := netip.ParsePrefix(part)
		if err != nil {
			addr, addrErr := netip.ParseAddr(part)
			if addrErr != nil {
				return nil, common.NewErrorf("invalid trusted proxy %q: expected an IP address or CIDR", part)
			}
			addr = addr.Unmap()
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		}
		if unmap4in6 && prefix.Addr().Is4In6() {
			if prefix.Bits() < 96 {
				return nil, common.NewErrorf("invalid trusted proxy %q: a v4-mapped prefix needs at least 96 bits", part)
			}
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
		}
		prefixes = append(prefixes, prefix.Masked())
	}
	return prefixes, nil
}

func (s *SettingService) GetWebAcmeEmail() (string, error) {
	return s.getString("webAcmeEmail")
}

// GetWebURI 返回面板对外地址的手工覆盖值(空表示未设置,由调用方自行推断)。
// 反代场景下面板推断不出对外地址,只能靠它,参见 sui uri 与前端 restartApp。
func (s *SettingService) GetWebURI() (string, error) {
	return s.getString("webURI")
}

func (s *SettingService) GetWebPath() (string, error) {
	webPath, err := s.getString("webPath")
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(webPath, "/") {
		webPath = "/" + webPath
	}
	if !strings.HasSuffix(webPath, "/") {
		webPath += "/"
	}
	return webPath, nil
}

func (s *SettingService) SetWebPath(webPath string) error {
	if !strings.HasPrefix(webPath, "/") {
		webPath = "/" + webPath
	}
	if !strings.HasSuffix(webPath, "/") {
		webPath += "/"
	}
	return s.setString("webPath", webPath)
}

func (s *SettingService) GetSecret() ([]byte, error) {
	secret, err := s.getString("secret")
	if secret == defaultValueMap["secret"] {
		err := s.saveSetting("secret", secret)
		if err != nil {
			logger.Warning("save secret failed:", err)
		}
	}
	return []byte(secret), err
}

// GetInstallId returns a random value that identifies this install, stored on
// first use. It is not a secret: it exists so that per-install schedules (the
// acme renewal minute, see cronjob.acmeRenewSpec) spread across installs and
// stay put across restarts, without deriving them from the session key.
//
// The default is random per process, so until it is stored it is neither
// stable nor this install's: a save that fails is reported rather than handed
// back as if it were, and the caller falls back to something else.
func (s *SettingService) GetInstallId() (string, error) {
	id, err := s.getString("installId")
	if err != nil {
		return "", err
	}
	if id == defaultValueMap["installId"] {
		if err := s.saveSetting("installId", id); err != nil {
			return "", err
		}
	}
	return id, nil
}

func (s *SettingService) GetSessionMaxAge() (int, error) {
	return s.getInt("sessionMaxAge")
}

func (s *SettingService) GetTrafficAge() (int, error) {
	return s.getInt("trafficAge")
}

// GetLoginGuard returns the login rate limit's three knobs: how many failures
// are tolerated, over how many minutes, and how many minutes a ban then lasts.
// Zero or negative failures disables the limiter outright, which is why the
// caller gets the raw numbers rather than a "enabled" flag -- see loginGuard.
func (s *SettingService) GetLoginGuard() (maxFailures int, windowMinutes int, banMinutes int, err error) {
	if maxFailures, err = s.getInt("loginMaxFailures"); err != nil {
		return 0, 0, 0, err
	}
	if windowMinutes, err = s.getInt("loginFailWindow"); err != nil {
		return 0, 0, 0, err
	}
	if banMinutes, err = s.getInt("loginBanDuration"); err != nil {
		return 0, 0, 0, err
	}
	return maxFailures, windowMinutes, banMinutes, nil
}

// GetStatsBucketSeconds returns the bucket size (in seconds) that traffic
// samples are rounded down to before being stored. Larger buckets mean fewer
// rows at the cost of chart resolution. Falls back to the default on a missing
// or non-positive value.
func (s *SettingService) GetStatsBucketSeconds() (int64, error) {
	v, err := s.getInt("statsBucketSeconds")
	if err != nil {
		return 0, err
	}
	if v < 1 {
		def, _ := strconv.Atoi(defaultValueMap["statsBucketSeconds"])
		return int64(def), nil
	}
	return int64(v), nil
}

func (s *SettingService) GetTimeLocation() (*time.Location, error) {
	l, err := s.getString("timeLocation")
	if err != nil {
		return nil, err
	}
	if runtime.GOOS == "windows" {
		l = "Local"
	}
	location, err := time.LoadLocation(l)
	if err != nil {
		defaultLocation := defaultValueMap["timeLocation"]
		logger.Errorf("location <%v> not exist, using default location: %v", l, defaultLocation)
		return time.LoadLocation(defaultLocation)
	}
	return location, nil
}

func (s *SettingService) GetSubListen() (string, error) {
	return s.getString("subListen")
}

func (s *SettingService) GetSubPort() (int, error) {
	return s.getInt("subPort")
}

func (s *SettingService) SetSubPort(subPort int) error {
	return s.setInt("subPort", subPort)
}

func (s *SettingService) GetSubPath() (string, error) {
	subPath, err := s.getString("subPath")
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(subPath, "/") {
		subPath = "/" + subPath
	}
	if !strings.HasSuffix(subPath, "/") {
		subPath += "/"
	}
	return subPath, nil
}

func (s *SettingService) SetSubPath(subPath string) error {
	if !strings.HasPrefix(subPath, "/") {
		subPath = "/" + subPath
	}
	if !strings.HasSuffix(subPath, "/") {
		subPath += "/"
	}
	return s.setString("subPath", subPath)
}

func (s *SettingService) GetSubDomain() (string, error) {
	return s.getString("subDomain")
}

func (s *SettingService) GetSubCertFile() (string, error) {
	return s.getString("subCertFile")
}

func (s *SettingService) GetSubKeyFile() (string, error) {
	return s.getString("subKeyFile")
}

func (s *SettingService) GetSubCertMode() (string, error) {
	return s.getString("subCertMode")
}

// GetSubNginx 是订阅侧的「由反向代理终结 TLS」,语义与 webNginx 对称:
// 开着时订阅服务只跑明文 HTTP,TLS 交给前面的 nginx。
// 空字符串表示尚未设置,按 false 处理(避免 ParseBool("") 报错);读失败按 GetWebNginx
// 同样的理由往上传,不塌成 false。
func (s *SettingService) GetSubNginx() (bool, error) {
	v, err := s.getString("subNginx")
	if err != nil {
		return false, err
	}
	if v == "" {
		return false, nil
	}
	return strconv.ParseBool(v)
}

// ProxyVhostSpecs derives which reverse-proxy vhosts nginx should have from the
// settings ALREADY PERSISTED in the DB, for the startup reconciliation in
// app.syncNginxProxy. It shares BuildVhostSpecs with the API path that reads the
// form; the two must produce identical results.
//
// Every read error is reported rather than defaulted away: the reconciliation
// deletes any generated vhost whose side comes back disabled, so collapsing a failed
// read to Enabled=false would tear down a live 443 entrypoint over a transient DB
// error. Every key here is in defaultValueMap, so a missing row yields the default —
// reaching this path means the read itself failed.
func (s *SettingService) ProxyVhostSpecs() ([]ProxySide, error) {
	var firstErr error
	keep := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	get := func(f func() (string, error)) string { v, err := f(); keep(err); return v }
	getInt := func(f func() (int, error)) int { v, err := f(); keep(err); return v }
	getBool := func(f func() (bool, error)) bool { v, err := f(); keep(err); return v }

	sides := []ProxySide{
		{
			Name: "panel", Enabled: getBool(s.GetWebNginx), Domain: get(s.GetWebDomain),
			Path: get(s.GetWebPath), Listen: get(s.GetListen), Port: getInt(s.GetPort),
			CertFile: get(s.GetCertFile), KeyFile: get(s.GetKeyFile),
		},
		{
			Name: "subscription", Enabled: getBool(s.GetSubNginx), Domain: get(s.GetSubDomain),
			Path: get(s.GetSubPath), Listen: get(s.GetSubListen), Port: getInt(s.GetSubPort),
			CertFile: get(s.GetSubCertFile), KeyFile: get(s.GetSubKeyFile),
		},
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return sides, nil
}

func (s *SettingService) GetSubAcmeEmail() (string, error) {
	return s.getString("subAcmeEmail")
}

func (s *SettingService) GetSubUpdates() (int, error) {
	return s.getInt("subUpdates")
}

func (s *SettingService) GetSubEncode() (bool, error) {
	return s.getBool("subEncode")
}

func (s *SettingService) GetSubShowInfo() (bool, error) {
	return s.getBool("subShowInfo")
}

func (s *SettingService) GetSubURI() (string, error) {
	return s.getString("subURI")
}

// GetGlobalReset returns the cron spec for resetting all clients' traffic;
// empty or "off" means disabled.
func (s *SettingService) GetGlobalReset() (string, error) {
	return s.getString("globalReset")
}

// GetGlobalResetArmed returns the next armed global traffic reset as a unix
// time (globalResetLast, despite its name), and the schedule it was armed for
// (globalResetArmed): the spec and the zone, as GlobalResetArmedFor builds it.
//
// The boundary only means something under the schedule that produced it, and
// carrying that schedule is what lets the reset job notice a change by itself.
// A boundary cleared on save instead would race the job: one tick that read
// the old spec just before the save committed would arm the old schedule
// again, and nothing would ever clear it.
func (s *SettingService) GetGlobalResetArmed() (int64, string, error) {
	str, err := s.getString("globalResetLast")
	if err != nil {
		return 0, "", err
	}
	next, err := strconv.ParseInt(str, 10, 64)
	if err != nil {
		return 0, "", err
	}
	armedFor, err := s.getString("globalResetArmed")
	if err != nil {
		return 0, "", err
	}
	return next, armedFor, nil
}

// GlobalResetArmedFor identifies a schedule as the reset job reads it. The
// zone is part of it: an armed boundary is a wall-clock time in one zone, and
// midnight there is not midnight anywhere else.
func GlobalResetArmedFor(spec string, loc *time.Location) string {
	return spec + "|" + loc.String()
}

// ArmGlobalReset records the next boundary and the schedule it belongs to, in
// tx so that the scheduled reset can commit it together with the reset itself.
func (s *SettingService) ArmGlobalReset(tx *gorm.DB, next int64, armedFor string) error {
	if err := upsertSetting(tx, "globalResetLast", strconv.FormatInt(next, 10)); err != nil {
		return err
	}
	return upsertSetting(tx, "globalResetArmed", armedFor)
}

// upsertSetting is saveSetting inside a caller's transaction. A row that was
// never seeded falls back to its default on read, so it may not exist yet.
func upsertSetting(tx *gorm.DB, key, value string) error {
	result := tx.Model(model.Setting{}).Where("key = ?", key).Update("value", value)
	if result.Error != nil || result.RowsAffected > 0 {
		return result.Error
	}
	return tx.Create(&model.Setting{Key: key, Value: value}).Error
}

func (s *SettingService) GetFinalSubURI(host string) (string, error) {
	allSetting, err := s.GetAllSetting()
	if err != nil {
		return "", err
	}
	SubURI := (*allSetting)["subURI"]
	if SubURI != "" {
		return SubURI, nil
	}
	// TLS 判定必须与 sub.go 的实际行为一致【且按同样的优先级】:subNginx 最先短路——
	// 订阅自身跑明文,对外由 nginx 在 443 说 https,链接里既不能是 http 也不能带订阅
	// 自身的内网端口;其后才是 acme 模式,或证书/私钥【任一】非空即尝试 TLS。早先这里
	// 要求两者都填,只填一个时 sub 服务已经在跑 https,本函数生成的订阅链接却还是
	// http——而这是真正发给客户端的地址。判定与 sui uri 同源。
	subNginx := runtime.GOOS != "windows" && (*allSetting)["subNginx"] == "true"
	protocol := "http"
	if subNginx || (*allSetting)["subCertMode"] == "acme" ||
		(*allSetting)["subKeyFile"] != "" || (*allSetting)["subCertFile"] != "" {
		protocol = "https"
	}
	if (*allSetting)["subDomain"] != "" {
		host = (*allSetting)["subDomain"]
	}
	// 协议默认端口不写进 URL。注意必须【先比较后拼冒号】:早先写成 ":"+port 再跟
	// "80"/"443" 比,永远不相等,省略逻辑是死代码,链接一直带着 :80 / :443。
	// 判定顺序与前端 buildURL 保持一致。
	port := (*allSetting)["subPort"]
	if subNginx || port == "" || (protocol == "http" && port == "80") || (protocol == "https" && port == "443") {
		port = ""
	} else {
		port = ":" + port
	}
	// This is the one place the host becomes a URL. Callers hand over the bare
	// form (api.bareHost, botHostname) and subDomain is raw settings input, so
	// an IPv6 literal is unbracketed in both — without this the port would read
	// as another hextet and the whole link would be unusable.
	return protocol + "://" + util.HostForURI(host) + port + (*allSetting)["subPath"], nil
}

func (s *SettingService) GetConfig() (string, error) {
	return readBaseConfig(database.GetDB())
}

func (s *SettingService) SetConfig(config string) error {
	return s.setString("config", config)
}

// SubRealityMLKEM reports whether this panel's own Reality inbounds are served
// to mihomo with its ML-KEM key share kept (#346): support-x25519mlkem768 in
// the Clash export and on stored vless share links. On by default -- their
// server is the embedded sing-box, which handles it -- and a switch so an
// operator whose front or handshake target chokes on the larger ClientHello can
// go back to mihomo's own default. Like SubRemarkPrefix it reads through the
// caller's db, and flipping it rebuilds the stored links.
func (s *SettingService) SubRealityMLKEM(db *gorm.DB) bool {
	setting := &model.Setting{}
	value := defaultValueMap["subRealityMLKEM"]
	if err := db.Model(model.Setting{}).Where("key = ?", "subRealityMLKEM").First(setting).Error; err == nil {
		value = setting.Value
	}
	enabled, err := strconv.ParseBool(value)
	return err != nil || enabled
}

// SubRemarkPrefix reports whether node names in subscriptions and stored
// client links are prefixed with the client's remark. It reads through the
// caller's db so it sees a value saved earlier in the same transaction.
func (s *SettingService) SubRemarkPrefix(db *gorm.DB) bool {
	setting := &model.Setting{}
	value := defaultValueMap["subRemarkPrefix"]
	if err := db.Model(model.Setting{}).Where("key = ?", "subRemarkPrefix").First(setting).Error; err == nil {
		value = setting.Value
	}
	enabled, err := strconv.ParseBool(value)
	return err != nil || enabled
}

func (s *SettingService) SaveConfig(tx *gorm.DB, config json.RawMessage) error {
	configs, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	return upsertSetting(tx, "config", string(configs))
}

func (s *SettingService) Save(tx *gorm.DB, data json.RawMessage) error {
	var err error
	var settings map[string]string
	err = json.Unmarshal(data, &settings)
	if err != nil {
		return err
	}
	// Refused, not skipped. These keys were already stripped from
	// GetAllSetting, but Save accepted whatever it was posted -- and this is
	// reachable as a plain POST api/save with object "settings" by any
	// authenticated caller, apiv2 token holders included. Writing `secret`
	// there re-keys the session store and logs every operator out; writing
	// `config` replaces the sing-box base config through a form that is not
	// supposed to touch it, and without the core restart the real path does.
	//
	// An error rather than a silent drop: a caller sending one of these is
	// either confused or probing, and both deserve to hear about it.
	for key := range settings {
		if protectedSettings[key] {
			return common.NewError("setting is not writable here: ", key)
		}
	}
	// Ignore accidental surrounding whitespace while preserving spaces inside
	// values such as certificate paths and URLs. This happens up front rather
	// than per key inside the loop: the mode flags below are read straight out
	// of the map, so trimming later would let one request decide the checks
	// from the raw value while storing the trimmed one.
	for key, value := range settings {
		settings[key] = strings.TrimSpace(value)
	}
	newZone, hasZone := settings["timeLocation"]
	var oldZone string
	if hasZone {
		var current model.Setting
		err := tx.Where("key = ?", "timeLocation").First(&current).Error
		if err != nil && err != gorm.ErrRecordNotFound {
			return err
		}
		if err == gorm.ErrRecordNotFound {
			oldZone = defaultValueMap["timeLocation"]
		} else {
			oldZone = current.Value
		}
	}

	// When ACME auto-cert is enabled the manual cert/key paths are unused (and
	// may be stale/deleted), so skip their file-existence check below.
	// nginx 模式下面板自身只跑 HTTP,web 侧 cert/key 同样不使用,也跳过检查
	// (此时证书可能尚未申请,路径还不存在)。
	//
	// Read through tx when the save does not carry them: the settings page
	// posts only what it changed (upstream #1374), so a new certificate path
	// typed on a panel already in ACME or proxy mode arrives without the mode.
	webAcme := postedOrStored(tx, settings, "webCertMode") == "acme"
	subAcme := postedOrStored(tx, settings, "subCertMode") == "acme"
	webNginx := postedOrStored(tx, settings, "webNginx") == "true"
	subNginx := postedOrStored(tx, settings, "subNginx") == "true"

	// Validate subJsonExt against the effective subJsonNoDefGrp whenever the
	// template changed or the default-groups toggle flipped. Leaving an
	// untouched template unchecked when neither changed keeps an older settings
	// page (or apiv2 caller posting every key) from failing unrelated saves
	// over a legacy template that predates these checks.
	prevSubJsonNoDefGrp, _ := strconv.ParseBool(postedOrStored(tx, nil, "subJsonNoDefGrp"))
	subJsonNoDefGrp, _ := strconv.ParseBool(postedOrStored(tx, settings, "subJsonNoDefGrp"))
	effectiveSubJsonExt, hasSubJsonExt := settings["subJsonExt"]
	subJsonExtChanged := hasSubJsonExt && !subJsonExtUnchanged(tx, effectiveSubJsonExt)
	if subJsonExtChanged || subJsonNoDefGrp != prevSubJsonNoDefGrp {
		if !hasSubJsonExt {
			effectiveSubJsonExt = postedOrStored(tx, nil, "subJsonExt")
		}
		if err = ValidateSubJsonExtWithOptions(effectiveSubJsonExt, subJsonNoDefGrp); err != nil {
			return err
		}
	}

	for key, obj := range settings {
		// A write-only credential arrives empty on every save that did not
		// retype it -- GetAllSetting never sent the stored value out, so the
		// form has nothing to send back. Writing that through would clear the
		// token the first time the operator changed any other field on the
		// page. Empty means "leave it alone"; to change one, type the new
		// value.
		if obj == "" && isNotifySecret(key) {
			continue
		}
		if isNotifySecretFlag(key) || key == notifyKindsKey {
			continue
		}
		if key == "webTrustedProxies" {
			if _, err = parseTrustedProxies(obj); err != nil {
				return err
			}
		}
		if key == "proxyProtoTrusted" {
			if _, err = parseProxyProtoFronts(obj); err != nil {
				return err
			}
		}
		if key == xffTrustedCDNKey {
			if _, err = parseXFFTrustedCDN(obj); err != nil {
				return err
			}
		}
		if key == "subCustomHeaders" {
			if _, err = ParseSubCustomHeaders(obj); err != nil {
				return err
			}
		}
		if key == excludePkgURLsKey {
			urls, perr := parseExcludePkgURLs(obj)
			if perr != nil {
				return perr
			}
			obj = strings.Join(urls, "\n")
		}
		if key == excludePkgIntervalKey {
			if _, err = parseExcludePkgInterval(obj); err != nil {
				return err
			}
		}
		// Secure file existence check
		if obj != "" &&
			(((key == "webCertFile" || key == "webKeyFile") && !webAcme && !webNginx) ||
				((key == "subCertFile" || key == "subKeyFile") && !subAcme && !subNginx)) {
			err = s.fileExists(obj)
			if err != nil {
				return common.NewError(" -> ", obj, " is not exists")
			}
		}

		// 域名会进 nginx 的 server_name、Host 校验和证书目录名,通配符在这些位置全都
		// 不成立——DomainValidator 按 Host 逐字比对,「*.example.com」永远匹配不上,
		// 面板会整个 403,而 sui setting 没有改域名的 flag,只能重置或改库才能救回。
		if (key == "webDomain" || key == "subDomain") && strings.Contains(obj, "*") {
			return common.NewErrorf("%s 不能是通配符域名: %q;请填一个具体的主机名(通配符证书对具体主机名同样生效)", key, obj)
		}

		// Correct Pathes start and ends with `/`
		if key == "webPath" ||
			key == "subPath" {
			if !strings.HasPrefix(obj, "/") {
				obj = "/" + obj
			}
			if !strings.HasSuffix(obj, "/") {
				obj += "/"
			}
		}

		// A bad spec used to be accepted here and only logged at the next panel
		// start, so the reset silently never ran. Nothing else to do on a
		// change: ResetTrafficJob sees that the armed boundary belongs to
		// another schedule and re-arms (see GetGlobalResetArmed).
		if key == "globalReset" && obj != "" && obj != "off" {
			if _, err = CronParser.Parse(obj); err != nil {
				return common.NewError("invalid cron spec <", obj, ">: ", err)
			}
		}

		// Delete all stats if it is set to 0
		if key == "trafficAge" && obj == "0" {
			if err = purgeStatsHistory(tx); err != nil {
				return err
			}
		}
		if (key == changesLogKey || key == accessHistoryKey || key == accessDiskKey) && obj != "true" && obj != "false" {
			return common.NewErrorf("invalid %s: enter true or false", key)
		}
		if key == changesAgeKey {
			days, err := changeRetentionDays(obj)
			if err != nil {
				return err
			}
			obj = strconv.FormatInt(days, 10)
		}
		write := tx.Model(model.Setting{}).Where("key = ?", key).Update("value", obj)
		if write.Error != nil {
			return write.Error
		}
		// These policies are not seeded by the settings GET. Insert
		// a missing policy in this same transaction; other settings retain
		// their existing write behavior.
		if write.RowsAffected == 0 && (key == changesLogKey || key == changesAgeKey || key == accessHistoryKey || key == accessDiskKey) {
			if err := tx.Create(&model.Setting{Key: key, Value: obj}).Error; err != nil {
				return err
			}
		}
	}
	if err = checkCertPairs(tx, settings); err != nil {
		return err
	}
	if hasZone && newZone != oldZone {
		return rebaseMonthlyResets(tx, oldZone, newZone, time.Now().Unix())
	}
	return err
}

// postedOrStored is the value a settings save leaves for key: the posted one,
// else the stored one, else its default.
func postedOrStored(tx *gorm.DB, posted map[string]string, key string) string {
	if v, ok := posted[key]; ok {
		return v
	}
	var row model.Setting
	if err := tx.Where("key = ?", key).Limit(1).Find(&row).Error; err != nil || row.Id == 0 {
		return defaultValueMap[key]
	}
	return strings.TrimSpace(row.Value)
}

// certPairSides are the settings each server reads to decide whether it serves
// its own certificate: web.go and sub.go, in the order they look at them.
var certPairSides = []struct{ name, cert, key, mode, nginx string }{
	{"web", "webCertFile", "webKeyFile", "webCertMode", "webNginx"},
	{"sub", "subCertFile", "subKeyFile", "subCertMode", "subNginx"},
}

// checkCertPairs refuses a save that leaves a server with only one of its
// certificate and key (upstream #1363). Both servers refuse to start on that,
// and the per-key checks in Save cannot see it -- so it used to be stored and
// only fail at the next restart, with the panel already down and nothing left
// to fix it from.
//
// It reads the rows back through tx, so it judges what the save leaves rather
// than what it was sent, and only for a side the save touched: one whose pair
// no restart reads -- the proxy terminates TLS, or ACME issues the certificate
// -- is not held to it, as the servers do not hold it either.
func checkCertPairs(tx *gorm.DB, posted map[string]string) error {
	for _, side := range certPairSides {
		touched := false
		for _, key := range []string{side.cert, side.key, side.mode, side.nginx} {
			if _, ok := posted[key]; ok {
				touched = true
			}
		}
		if !touched {
			continue
		}
		values := map[string]string{}
		for _, key := range []string{side.cert, side.key, side.mode, side.nginx} {
			var row model.Setting
			if err := tx.Where("key = ?", key).Limit(1).Find(&row).Error; err != nil {
				return err
			}
			if row.Id == 0 {
				row.Value = defaultValueMap[key]
			}
			values[key] = row.Value
		}
		if runtime.GOOS != "windows" && values[side.nginx] == "true" {
			continue
		}
		if values[side.mode] == "acme" {
			continue
		}
		cert, key := values[side.cert], values[side.key]
		if (cert == "") == (key == "") {
			continue
		}
		set, missing := side.cert, side.key
		if cert == "" {
			set, missing = side.key, side.cert
		}
		return common.NewError(side.name, ": TLS needs both a certificate and a key: ", set,
			" is set but ", missing, " is empty. Set both to serve HTTPS, or clear both to serve HTTP.")
	}
	return nil
}

func (s *SettingService) GetSubJsonExt() (string, error) {
	return s.getString("subJsonExt")
}

// GetSubJsonNoDefGrp reports whether the default "proxy"/"auto" outbounds
// should be omitted from a JSON subscription. When true, only "direct" (and
// "block" when referenced) are injected alongside any custom outbound_groups.
func (s *SettingService) GetSubJsonNoDefGrp() (bool, error) {
	return s.getBool("subJsonNoDefGrp")
}

func (s *SettingService) GetSubClashExt() (string, error) {
	return s.getString("subClashExt")
}

// GetSubClashNoDefGrp reports whether the default "Proxy"/"Auto" proxy-groups
// should never be injected into a Clash subscription. When true, the config is
// left with exactly the groups the user defined.
func (s *SettingService) GetSubClashNoDefGrp() (bool, error) {
	return s.getBool("subClashNoDefGrp")
}

// GetSubClashSprtAll reports whether a case-insensitive "all" entry inside a
// custom proxy-group's "proxies" list should be expanded into every generated
// proxy tag.
func (s *SettingService) GetSubClashSprtAll() (bool, error) {
	return s.getBool("subClashSprtAll")
}

// GetSubClashUdp reports whether generated Clash proxies should carry
// "udp: true" by default. Mihomo disables UDP unless the proxy opts in, so
// without it VMess/VLESS/Trojan/Shadowsocks/SOCKS nodes reach the client with
// UDP off. The QUIC-based protocols are not affected: mihomo carries UDP on
// those regardless.
func (s *SettingService) GetSubClashUdp() (bool, error) {
	return s.getBool("subClashUdp")
}

// GetSubClashFlags returns the three Clash toggles ConvertToClashMeta needs on
// every subscription fetch, in one query instead of three.
func (s *SettingService) GetSubClashFlags() (noDefGrp bool, sprtAll bool, udp bool, err error) {
	flags, err := s.getBools("subClashNoDefGrp", "subClashSprtAll", "subClashUdp")
	if err != nil {
		return false, false, false, err
	}
	return flags["subClashNoDefGrp"], flags["subClashSprtAll"], flags["subClashUdp"], nil
}

func (s *SettingService) fileExists(path string) error {
	_, err := os.Stat(path)
	return err
}
