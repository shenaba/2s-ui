//go:build !linux

package openvpn

import (
	"encoding/json"
	"errors"
)

// The external driver needs Linux process supervision and iptables. Other
// platforms can still manage remote nodes and run native sing-box endpoints.
type Manager struct{}

func NewManager() *Manager           { return &Manager{} }
func (*Manager) Start() error        { return nil }
func (*Manager) Stop()               {}
func (*Manager) Remove(string) error { return nil }
func (*Manager) Apply(string, json.RawMessage) error {
	return errors.New("panel-managed OpenVPN inbounds require a Linux host")
}
