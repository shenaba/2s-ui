package api

import (
	"crypto/subtle"
	"encoding/json"
	"strconv"
	"sync"
	"time"

	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/util/common"

	"github.com/gin-gonic/gin"
)

type TokenInMemory struct {
	Token    string
	Expiry   int64
	Username string
}

type APIv2Handler struct {
	ApiService
	// tokens is read on every apiv2 request (checkToken) and replaced by
	// ReloadTokens after a token add/delete; the master calls apiv2 constantly,
	// so guard both against a data race.
	tokenRefreshMu sync.Mutex // serialises load + publication, not request auth
	tokensMu       sync.RWMutex
	tokens         *[]TokenInMemory
}

func NewAPIv2Handler(g *gin.RouterGroup) *APIv2Handler {
	a := &APIv2Handler{}
	a.ReloadTokens()
	a.initRouter(g)
	return a
}

func (a *APIv2Handler) initRouter(g *gin.RouterGroup) {
	g.Use(func(c *gin.Context) {
		a.checkToken(c)
	})
	g.POST("/:postAction", a.postHandler)
	g.GET("/:getAction", a.getHandler)
}

func (a *APIv2Handler) postHandler(c *gin.Context) {
	// FormValue normally blocks only after the initial auth middleware.
	// Authenticate again after that read, including a streamed DB upload.
	if err := parsePanelForm(c, 32<<20); err != nil {
		jsonMsg(c, "", common.NewError("invalid form"))
		return
	}
	username := a.findUsername(c)
	if username == "" || username != c.GetString("username") {
		jsonMsg(c, "", common.NewError("invalid token"))
		return
	}
	action := c.Param("postAction")

	switch action {
	case "save":
		// sync=true asks for the immediate node fanout the web UI always gets.
		// It controls latency only — without it a change still reaches nodes
		// via the periodic ReconcileAllOnline safety net. Loop safety for pushed
		// changes lives in expectedClients' node_id scoping, not in this flag.
		// Malformed values are rejected: silently degrading to "no fanout"
		// would report success while nodes stay stale until the next reconcile.
		fanout := false
		if v := c.Request.FormValue("sync"); v != "" {
			parsed, err := strconv.ParseBool(v)
			if err != nil {
				jsonMsg(c, "sync", err)
				return
			}
			fanout = parsed
		}
		hostname, err := a.canonicalHost(c)
		if err != nil {
			jsonMsg(c, "", err)
			return
		}
		a.ApiService.Save(c, username, fanout, hostname)
	case "restartApp":
		a.ApiService.RestartApp(c)
	case "restartSb":
		a.ApiService.RestartSb(c)
	case "maintenance":
		a.ApiService.SetMaintenance(c)
	case "resetTraffic":
		a.ApiService.ResetTraffic(c)
	case "linkConvert":
		a.ApiService.LinkConvert(c)
	case "subConvert":
		a.ApiService.SubConvert(c)
	case "testAcme":
		a.ApiService.TestAcme(c)
	case "importdb":
		a.ApiService.ImportDb(c)
	case "getCertPing":
		a.ApiService.GetCertPing(c)
	case "closeSessions":
		a.ApiService.CloseSessions(c, false)
	case "clusterBans":
		a.ApiService.ApplyClusterBans(c)
	case "applyOutboundPolicy":
		a.applyOutboundPolicy(c, username)
	case "applyWireGuardRoutes":
		a.applyWireGuardRoutes(c, username)
	default:
		jsonMsg(c, "failed", common.NewError("unknown action: ", action))
	}
}

func (a *APIv2Handler) getHandler(c *gin.Context) {
	action := c.Param("getAction")

	switch action {
	case "load":
		a.ApiService.LoadData(c)
	case "inbounds", "outbounds", "endpoints", "services", "tls", "clients", "config", "rules", "dnsrules", "dnsservers":
		err := a.ApiService.LoadPartialData(c, []string{action})
		if err != nil {
			jsonMsg(c, action, err)
		}
		return
	case "users":
		a.ApiService.GetUsers(c)
	case "settings":
		a.ApiService.GetSettings(c)
	case "stats":
		a.ApiService.GetStats(c)
	case "status":
		a.ApiService.GetStatus(c)
	case "onlines":
		a.ApiService.GetOnlines(c)
	case "onlineIps":
		a.ApiService.GetOnlineIps(c)
	case "accessRecords":
		a.ApiService.GetAccessRecords(c, false)
	case "sessions":
		a.ApiService.GetSessions(c, false)
	case "clusterIps":
		a.ApiService.GetClusterIps(c)
	case "logs":
		a.ApiService.GetLogs(c)
	case "changes":
		a.ApiService.CheckChanges(c)
	case "keypairs":
		a.ApiService.GetKeypairs(c)
	case "getdb":
		a.ApiService.GetDb(c)
	case "checkOutbound":
		a.ApiService.GetCheckOutbound(c)
	default:
		jsonMsg(c, "failed", common.NewError("unknown action: ", action))
	}
}

func (a *APIv2Handler) findUsername(c *gin.Context) string {
	token := c.Request.Header.Get("Token")
	if token == "" {
		// Otherwise an empty header would match a stored token that is somehow
		// empty, and every comparison below runs for nothing on every
		// unauthenticated probe.
		return ""
	}
	now := time.Now().Unix()
	a.tokensMu.RLock()
	defer a.tokensMu.RUnlock()
	if a.tokens == nil {
		return ""
	}
	// Read-only: expired entries are skipped, not spliced out mid-range (that
	// skipped the following token); physical removal happens in ReloadTokens.
	for _, t := range *a.tokens {
		if t.Expiry != 0 && t.Expiry <= now {
			continue
		}
		// Constant time, so how long the rejection takes does not reveal how
		// many leading characters of a guess were right.
		if subtle.ConstantTimeCompare([]byte(t.Token), []byte(token)) == 1 {
			return t.Username
		}
	}
	return ""
}

func (a *APIv2Handler) checkToken(c *gin.Context) {
	username := a.findUsername(c)
	if username != "" {
		c.Set("username", username)
		c.Next()
		return
	}
	jsonMsg(c, "", common.NewError("invalid token"))
	c.Abort()
}

func (a *APIv2Handler) ReloadTokens() {
	// Prevent a slower old database snapshot from overwriting a newer one
	// after concurrent token edits. Auth readers can keep using the last
	// published snapshot while the new one is loading.
	a.tokenRefreshMu.Lock()
	defer a.tokenRefreshMu.Unlock()

	tokens, err := a.ApiService.LoadTokens()
	if err != nil {
		logger.Error("unable to load tokens: ", err)
		return
	}
	var newTokens []TokenInMemory
	if err = json.Unmarshal(tokens, &newTokens); err != nil {
		// Published only on success. Installing the half-filled slice from a
		// failed unmarshal revoked every working token until the next reload --
		// and the reload only runs on an add or a delete, so the panel's own
		// node fanout would keep failing with nobody touching anything.
		logger.Error("unable to load tokens: ", err)
		return
	}
	a.tokensMu.Lock()
	a.tokens = &newTokens
	a.tokensMu.Unlock()
}
