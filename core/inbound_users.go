package core

import (
	"reflect"

	suiAnytls "github.com/shenaba/2s-ui/core/protocol/anytls"
	suiHysteria "github.com/shenaba/2s-ui/core/protocol/hysteria"
	suiHysteria2 "github.com/shenaba/2s-ui/core/protocol/hysteria2"
	suiMieru "github.com/shenaba/2s-ui/core/protocol/mieru"
	suiTrojan "github.com/shenaba/2s-ui/core/protocol/trojan"
	suiTuic "github.com/shenaba/2s-ui/core/protocol/tuic"
	suiVless "github.com/shenaba/2s-ui/core/protocol/vless"
	suiVmess "github.com/shenaba/2s-ui/core/protocol/vmess"

	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing-box/protocol/shadowsocks"
	sbCommon "github.com/sagernet/sing/common"
)

func (c *Core) UpdateInboundUsers(config []byte) (bool, error) {
	box, err := c.running()
	if err != nil {
		return false, err
	}
	var inboundConfig option.Inbound
	if err = inboundConfig.UnmarshalJSONContext(box.ctx, config); err != nil {
		return false, err
	}
	// Serialize the in-place update with replacement/removal so its recipe
	// always reflects the component that actually received the new table.
	inboundManager := box.inbound
	inboundManager.mutate.Lock()
	defer inboundManager.mutate.Unlock()
	inb, found := inboundManager.get(inboundConfig.Tag)
	if !found {
		return false, nil
	}
	switch options := inboundConfig.Options.(type) {
	case *option.VLESSInboundOptions:
		if in, ok := inb.(*suiVless.Inbound); ok {
			return updateUserList(inboundManager, inboundConfig.Tag, options,
				func(o *option.VLESSInboundOptions) *[]option.VLESSUser { return &o.Users },
				func(u option.VLESSUser) string { return u.Name }, in.UpdateUsers, true)
		}
	case *option.VMessInboundOptions:
		if in, ok := inb.(*suiVmess.Inbound); ok {
			return updateUserList(inboundManager, inboundConfig.Tag, options,
				func(o *option.VMessInboundOptions) *[]option.VMessUser { return &o.Users },
				func(u option.VMessUser) string { return u.Name }, in.UpdateUsers, true)
		}
	case *option.TrojanInboundOptions:
		if in, ok := inb.(*suiTrojan.Inbound); ok {
			return updateUserList(inboundManager, inboundConfig.Tag, options,
				func(o *option.TrojanInboundOptions) *[]option.TrojanUser { return &o.Users },
				func(u option.TrojanUser) string { return u.Name }, in.UpdateUsers, true)
		}
	case *option.TUICInboundOptions:
		if in, ok := inb.(*suiTuic.Inbound); ok {
			return updateUserList(inboundManager, inboundConfig.Tag, options,
				func(o *option.TUICInboundOptions) *[]option.TUICUser { return &o.Users },
				func(u option.TUICUser) string { return u.Name }, in.UpdateUsers, true)
		}
	case *option.HysteriaInboundOptions:
		if in, ok := inb.(*suiHysteria.Inbound); ok {
			return updateUserList(inboundManager, inboundConfig.Tag, options,
				func(o *option.HysteriaInboundOptions) *[]option.HysteriaUser { return &o.Users },
				func(u option.HysteriaUser) string { return u.Name }, in.UpdateUsers, true)
		}
	case *option.Hysteria2InboundOptions:
		if in, ok := inb.(*suiHysteria2.Inbound); ok {
			return updateUserList(inboundManager, inboundConfig.Tag, options,
				func(o *option.Hysteria2InboundOptions) *[]option.Hysteria2User { return &o.Users },
				func(u option.Hysteria2User) string { return u.Name }, in.UpdateUsers, true)
		}
	case *option.AnyTLSInboundOptions:
		if in, ok := inb.(*suiAnytls.Inbound); ok {
			return updateUserList(inboundManager, inboundConfig.Tag, options,
				func(o *option.AnyTLSInboundOptions) *[]option.AnyTLSUser { return &o.Users },
				func(u option.AnyTLSUser) string { return u.Name }, in.UpdateUsers, true)
		}
	case *suiMieru.InboundOptions:
		if in, ok := inb.(*suiMieru.Inbound); ok {
			return updateUserList(inboundManager, inboundConfig.Tag, options,
				func(o *suiMieru.InboundOptions) *[]suiMieru.User { return &o.Users },
				func(u suiMieru.User) string { return u.Name }, in.UpdateUsers, false)
		}
	case *option.ShadowsocksInboundOptions:
		if options.Managed || len(options.Users) == 0 {
			return false, nil
		}
		if in, ok := inb.(*shadowsocks.MultiInbound); ok {
			return updateUserList(inboundManager, inboundConfig.Tag, options,
				func(o *option.ShadowsocksInboundOptions) *[]option.ShadowsocksUser { return &o.Users },
				func(u option.ShadowsocksUser) string { return u.Name },
				func(users []option.ShadowsocksUser) error {
					return in.UpdateUsers(sbCommon.Map(users, func(it option.ShadowsocksUser) string {
						return it.Name
					}), sbCommon.Map(users, func(it option.ShadowsocksUser) string {
						return it.Password
					}))
				}, true)
		}
	}
	return false, nil
}

// A same-name rekey is not user removal. Existing multiplex and QUIC
// carriers may outlive a hot user-table swap. For protocols that do not
// themselves cut rekeyed carriers, request the service's remove-and-rebuild
// path rather than leaving an old authenticated carrier running. Unrelated
// listeners are left in place.
func updateUserList[O, U any](m *inboundManager, tag string, next *O,
	users func(*O) *[]U, name func(U) string, apply func([]U) error, mustRestartOnRekey bool,
) (bool, error) {
	current, known := m.options(tag).(*O)
	if !known {
		return false, nil
	}
	if mustRestartOnRekey && inboundUserRekeyed(*users(current), *users(next), name) {
		return false, nil
	}
	if err := apply(*users(next)); err != nil {
		return true, err
	}

	// Copy only the applied user table, not unrelated listener options.
	updated := *current
	*users(&updated) = *users(next)
	m.access.Lock()
	r := m.recipes[tag]
	r.options = &updated
	m.recipes[tag] = r
	m.access.Unlock()
	return true, nil
}

func inboundUserRekeyed[U any](old, next []U, name func(U) string) bool {
	previous := make(map[string]U, len(old))
	for _, u := range old {
		previous[name(u)] = u
	}
	for _, u := range next {
		if before, ok := previous[name(u)]; ok && !reflect.DeepEqual(before, u) {
			return true
		}
	}
	return false
}
