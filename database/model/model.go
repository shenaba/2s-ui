package model

import "encoding/json"

type Setting struct {
	Id    uint   `json:"id" form:"id" gorm:"primaryKey;autoIncrement"`
	Key   string `json:"key" form:"key"`
	Value string `json:"value" form:"value"`
}

type Tls struct {
	Id     uint            `json:"id" form:"id" gorm:"primaryKey;autoIncrement"`
	Name   string          `json:"name" form:"name"`
	Server json.RawMessage `json:"server" form:"server"`
	Client json.RawMessage `json:"client" form:"client"`
}

type User struct {
	Id         uint   `json:"id" form:"id" gorm:"primaryKey;autoIncrement"`
	Username   string `json:"username" form:"username"`
	Password   string `json:"password" form:"password"`
	LastLogins string `json:"lastLogin"`
	// Base32 TOTP shared secret; empty means the second factor is off. Tagged
	// json:"-" because knowing it is enough to generate valid codes: the panel
	// hands it out exactly once, during enrolment, and never reads it back to
	// any caller afterwards.
	TwoFaSecret string `json:"-"`
	// Counter the last accepted code matched. A code stays valid for up to 90
	// seconds, so without this the same six digits could be replayed for the
	// rest of that window; anything at or below it is refused.
	TwoFaCounter int64 `json:"-"`
	// Whether TwoFaSecret is set, which is all the UI is ever told. It is
	// computed by the query that selects it, so it is read-only ("->") and
	// excluded from migrations ("-:migration") -- there is no such column.
	TwoFa bool `json:"twoFa" gorm:"->;-:migration"`
}

type LoginAttempt struct {
	Id    uint   `json:"id" gorm:"primaryKey;autoIncrement"`
	Scope string `json:"scope" gorm:"uniqueIndex:idx_login_attempt,priority:1"`
	Key   string `json:"key" gorm:"uniqueIndex:idx_login_attempt,priority:2"`
	// Failures counted since WindowStart. After a username ban is served,
	// Failures stays zero and WindowStart tracks the latest continued attack so
	// the username scope can rearm after a quiet period. Times are unix seconds.
	Failures    int   `json:"failures"`
	WindowStart int64 `json:"windowStart"`
	// Unix seconds until which logins are refused. A served username ban keeps
	// its old positive value while the row is disarmed; loginBanRemaining is the
	// authority on whether it is active. Wall-clock on purpose, like the IP
	// limit's bans: outliving the process is the whole point.
	BannedUntil int64 `json:"bannedUntil"`
}

type Client struct {
	// MasterId is the upstream master's client ID, not this panel's primary key.
	MasterId uint `json:"masterId" gorm:"default:0;not null"`
	Id       uint `json:"id" form:"id" gorm:"primaryKey;autoIncrement"`
	Enable   bool `json:"enable" form:"enable"`
	// Only quota-depleted clients are eligible for re-enabling on a traffic reset.
	// Old disabled rows have no reliable reason, so migrate them as still disabled.
	DisabledByQuota bool            `json:"-" gorm:"default:false;not null"`
	Name            string          `json:"name" form:"name"`
	Config          json.RawMessage `json:"config,omitempty" form:"config"`
	Inbounds        json.RawMessage `json:"inbounds" form:"inbounds"`
	Links           json.RawMessage `json:"links,omitempty" form:"links"`
	Volume          int64           `json:"volume" form:"volume"`
	Expiry          int64           `json:"expiry" form:"expiry"`
	Down            int64           `json:"down" form:"down"`
	Up              int64           `json:"up" form:"up"`
	Desc            string          `json:"desc" form:"desc"`
	Group           string          `json:"group" form:"group"`
	Remark          string          `json:"remark" form:"remark"`

	// Timestamps (unix seconds): creation time and last time the client had traffic
	CreatedAt int64 `json:"createdAt" form:"createdAt" gorm:"default:0;not null"`
	OnlineAt  int64 `json:"onlineAt" form:"onlineAt" gorm:"default:0;not null"`

	// Cap on concurrently connected source IPs; 0 = unlimited. Enforced by the
	// panel's own periodic scan of the connection tracker, not by sing-box.
	// Indexed because the scan runs every 10s asking for the rows above zero,
	// which are the rare ones -- exactly the shape an index answers cheaply.
	LimitIp int `json:"limitIp" form:"limitIp" gorm:"default:0;not null;index"`

	// Telegram user allowed to look this client up in the bot; 0 = nobody.
	// Bound through the bot, so the panel's own client form does not carry it
	// and ClientService.preserveServerManagedFields keeps an edit from writing
	// it back to zero. Indexed because every incoming bot message resolves the
	// sender through it.
	TgId int64 `json:"tgId" form:"tgId" gorm:"default:0;not null;index"`

	// Delay start and periodic reset. Delay start only holds the reset clock
	// until the client's first bytes, so it means nothing without auto reset,
	// and every write path clears the two together.
	DelayStart bool `json:"delayStart" form:"delayStart" gorm:"default:false;not null"`
	AutoReset  bool `json:"autoReset" form:"autoReset" gorm:"default:false;not null"`

	// Days between periodic resets, or zero when ResetDayOfMonth supplies the
	// schedule instead.
	ResetDays int `json:"resetDays" form:"resetDays" gorm:"default:0;not null"`

	// Day of the month the periodic reset lands on, 1-31; 0 keeps the plain
	// ResetDays period. It is stored rather than derived from NextReset because
	// a short month has to clamp -- 31 in February means the 28th -- and a
	// clamped date cannot be the anchor for the next one, or the day would walk
	// backwards to the 28th and stay there. Every boundary is recomputed from
	// this number instead. Not a cron spec for the same reason: cron matches the
	// day exactly, so `0 0 31 * *` skips February, April, June, September and
	// November outright -- five months with no reset at all.
	ResetDayOfMonth int `json:"resetDayOfMonth" form:"resetDayOfMonth" gorm:"default:0;not null"`

	// Last reset of this client's counters, in Unix milliseconds. Scheduled
	// resets use the scheduled boundary so both panels recognize the same event.
	TrafficResetAt int64 `json:"trafficResetAt" gorm:"default:0;not null"`
	NextReset      int64 `json:"nextReset" form:"nextReset" gorm:"default:0;not null"`
	TotalUp        int64 `json:"totalUp" form:"totalUp" gorm:"default:0;not null"`
	TotalDown      int64 `json:"totalDown" form:"totalDown" gorm:"default:0;not null"`
}

// MarshalJSON writes a client whose stored JSON columns do not hold JSON as
// one that has none: config and links left out, inbounds an empty list.
//
// encoding/json refuses a json.RawMessage that is not valid JSON, and the
// refusal is the whole document's. One damaged row -- written by hand, or
// restored from a broken backup -- made the client list, api/load and every
// save response fail to encode, and gin answers that with a 200 and an empty
// body, so the panel showed no clients at all and said nothing. Written this
// way the row stays in the list, where it can be seen, fixed or deleted;
// reportUnreadableClients names it in the log at start.
func (c Client) MarshalJSON() ([]byte, error) {
	type plain Client
	p := plain(c)
	if !validOrEmpty(p.Config) {
		p.Config = nil
	}
	if !validOrEmpty(p.Inbounds) {
		p.Inbounds = json.RawMessage("[]")
	}
	if !validOrEmpty(p.Links) {
		p.Links = nil
	}
	return json.Marshal(p)
}

func validOrEmpty(raw json.RawMessage) bool {
	return len(raw) == 0 || json.Valid(raw)
}

type Stats struct {
	Id uint64 `json:"id" gorm:"primaryKey;autoIncrement"`
	// date_time sits third in idx_stats_bucket, so that index cannot serve the
	// retention purge, which filters on date_time alone and scans the table
	// instead.
	DateTime  int64  `json:"dateTime" gorm:"uniqueIndex:idx_stats_bucket,priority:3;index:idx_stats_date_time"`
	Resource  string `json:"resource" gorm:"uniqueIndex:idx_stats_bucket,priority:1"`
	Tag       string `json:"tag" gorm:"uniqueIndex:idx_stats_bucket,priority:2"`
	Direction bool   `json:"direction" gorm:"uniqueIndex:idx_stats_bucket,priority:4"`
	Traffic   int64  `json:"traffic"`
	// Part of an uncommitted inbound sample from before its last quota
	// reset. It still belongs in the history, but not in the new quota.
	BeforeReset int64 `json:"-" gorm:"-"`
}

type TargetStats struct {
	Id       uint64 `json:"id" gorm:"primaryKey;autoIncrement"`
	DateTime int64  `json:"dateTime" gorm:"uniqueIndex:idx_target_stats_bucket,priority:3;index:idx_target_stats_date_time"`
	User     string `json:"user" gorm:"uniqueIndex:idx_target_stats_bucket,priority:1;size:100;default:''"`
	Target   string `json:"target" gorm:"uniqueIndex:idx_target_stats_bucket,priority:2;size:255"`
	Up       int64  `json:"up" gorm:"default:0"`
	Down     int64  `json:"down" gorm:"default:0"`
}

type Changes struct {
	Id       uint64          `json:"id" gorm:"primaryKey;autoIncrement"`
	DateTime int64           `json:"dateTime"`
	Actor    string          `json:"actor"`
	Key      string          `json:"key"`
	Action   string          `json:"action"`
	Obj      json.RawMessage `json:"obj"`
}

type Tokens struct {
	Id     uint   `json:"id" form:"id" gorm:"primaryKey;autoIncrement"`
	Desc   string `json:"desc" form:"desc"`
	Token  string `json:"token" form:"token"`
	Expiry int64  `json:"expiry" form:"expiry"`
	UserId uint   `json:"userId" form:"userId"`
	User   *User  `json:"user" gorm:"foreignKey:UserId;references:Id"`
}

type NodeTrafficCounter struct {
	Up   int64 `json:"up"`
	Down int64 `json:"down"`
}

type NodeTrafficSnapshots struct {
	ByID map[uint]NodeTrafficCounter `json:"byId"`
}

// Node is another 2s-ui panel managed by this one over its apiv2 (Token
// header). Only connection config and the last observed transition live in
// the DB — live status is kept in an in-memory snapshot (service/node.go).
type Node struct {
	Id       uint   `json:"id" form:"id" gorm:"primaryKey;autoIncrement"`
	Enable   bool   `json:"enable" form:"enable" gorm:"default:true;not null"`
	Name     string `json:"name" form:"name" gorm:"unique"`
	BaseUrl  string `json:"baseUrl" form:"baseUrl"` // scheme://host[:port], no path
	WebPath  string `json:"webPath" form:"webPath"` // remote panel web path, default "/app/"
	Token    string `json:"token,omitempty" form:"token"`
	Insecure bool   `json:"insecure" form:"insecure" gorm:"default:false;not null"`
	CertPin  string `json:"certPin" form:"certPin"` // leaf cert SHA-256, overrides Insecure
	Desc     string `json:"desc" form:"desc"`
	// Unix seconds of the last time the node was seen online; written only on
	// online -> offline/core-stopped transitions, not every heartbeat.
	LastSeen int64 `json:"lastSeen" form:"lastSeen" gorm:"default:0;not null"`

	// Dirty marks pending master-side edits that have not converged onto the
	// node yet; the heartbeat retriggers Reconcile while it is set.
	Dirty    bool  `json:"dirty" gorm:"default:false;not null"`
	LastSync int64 `json:"lastSync" gorm:"default:0;not null"`
	// Baselines holds the last successful per-client traffic snapshots by master ID.
	// Replaced on collection, cleared by client reset, and removed with the node.
	Baselines json.RawMessage `json:"-"`
}
