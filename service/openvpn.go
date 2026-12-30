package service

import (
	"encoding/json"

	"github.com/shenaba/2s-ui/logger"
)

// OpenVPNManager is the driver for the panel's external OpenVPN processes,
// implemented by service/openvpn.Manager. An interface here (rather than an
// import) keeps the dependency one-way: the openvpn package already imports
// this one to feed its traffic into the shared stats flush.
type OpenVPNManager interface {
	// Apply makes the local state match one inbound row: certificates,
	// server.conf, process running. Called on every openvpn inbound save.
	Apply(tag string, options json.RawMessage) error
	// Remove stops the process of a deleted inbound.
	Remove(tag string) error
}

// openvpnMgr is installed by app at start-up. Nil in tests and before then;
// every caller treats nil as "openvpn support not wired" and logs rather
// than fails — an inbound save must not break because the driver is absent.
var openvpnMgr OpenVPNManager

// SetOpenVPNManager installs the driver. Called once from app.Init.
func SetOpenVPNManager(m OpenVPNManager) { openvpnMgr = m }

func applyOpenVPN(tag string, options json.RawMessage) error {
	if openvpnMgr == nil {
		return nil
	}
	return openvpnMgr.Apply(tag, options)
}

func removeOpenVPN(tag string) {
	if openvpnMgr == nil {
		return
	}
	if err := openvpnMgr.Remove(tag); err != nil {
		logger.Warning("openvpn: stop ", tag, " failed: ", err)
	}
}

// isOurOpenVPN: only inbounds that live on THIS panel drive a process here.
// A replica (node_id set) belongs to its node.
func isOurOpenVPN(nodeId *uint, inboundType string) bool {
	return inboundType == "openvpn" && nodeId == nil
}
