package service

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/util/common"
	"gorm.io/gorm"
)

// Before is the reviewed membership and assignments, never a source of
// permissions. Read the entire named group again inside ConfigService.Save's
// transaction. A concurrent membership or access change needs a new preview.
type groupInbounds struct {
	Group  string          `json:"group"`
	Before map[uint][]uint `json:"before"`
	Add    []uint          `json:"add"`
	Remove []uint          `json:"remove"`
}

func (s *ClientService) saveGroupInbounds(tx *gorm.DB, data json.RawMessage, hostname string) (*ClientWrite, error) {
	var patch groupInbounds
	if err := json.Unmarshal(data, &patch); err != nil {
		return nil, err
	}
	if strings.TrimSpace(patch.Group) == "" || patch.Group == clusterGroup {
		return nil, common.NewError("choose a local client group")
	}
	ids := slices.Concat(patch.Add, patch.Remove)
	if len(ids) == 0 || slices.Contains(ids, uint(0)) {
		return nil, common.NewError("choose valid inbounds")
	}
	var inbounds []model.Inbound
	if err := tx.Select("id", "tag", "type", "options").Where("id IN ?", ids).Find(&inbounds).Error; err != nil {
		return nil, err
	}
	// Each id must exist and occur exactly once across both operations.
	if len(inbounds) != len(ids) {
		return nil, common.NewError("missing or repeated inbound")
	}
	for _, in := range inbounds {
		var opts map[string]json.RawMessage
		if len(in.Options) > 0 {
			if err := json.Unmarshal(in.Options, &opts); err != nil {
				return nil, err
			}
		}
		if ok, _ := inboundAssignment(in.Type, opts); !ok || in.Tag == "" {
			return nil, common.NewErrorf("inbound %q does not accept clients", in.Tag)
		}
	}

	var clients []*model.Client
	if err := tx.Select("id", "inbounds", "config", "links", "remark").
		Where("`group` = ? AND "+bindableClientsWhere, patch.Group, clusterGroup).Order("id").Find(&clients).Error; err != nil {
		return nil, err
	}
	stale := common.NewError("group membership or assignments changed, refresh and review again")
	if len(clients) == 0 || len(clients) != len(patch.Before) {
		return nil, stale
	}
	remove := make(map[uint]bool, len(patch.Remove))
	for _, id := range patch.Remove {
		remove[id] = true
	}
	changed := make([]*model.Client, 0, len(clients))
	touched := make(map[uint]bool)
	for _, client := range clients {
		var old []uint
		if err := json.Unmarshal(client.Inbounds, &old); err != nil {
			return nil, err
		}
		if before, ok := patch.Before[client.Id]; !ok || !slices.Equal(before, old) {
			return nil, stale
		}
		next := make([]uint, 0, len(old)+len(patch.Add))
		for _, id := range old {
			if remove[id] {
				touched[id] = true
			} else {
				next = append(next, id)
			}
		}
		for _, id := range patch.Add {
			if !slices.Contains(old, id) {
				next = append(next, id)
				touched[id] = true
			}
		}
		if slices.Equal(old, next) {
			continue
		}
		raw, err := json.Marshal(next)
		if err != nil {
			return nil, err
		}
		client.Inbounds = raw
		changed = append(changed, client)
	}
	if len(changed) == 0 {
		return &ClientWrite{}, nil
	}
	if err := s.updateLinksWithFixedInbounds(tx, changed, hostname); err != nil {
		return nil, err
	}
	for _, client := range changed {
		if err := tx.Model(client).Select("inbounds", "links").Updates(client).Error; err != nil {
			return nil, err
		}
	}
	return &ClientWrite{
		Ids:        clientIds(changed),
		InboundIds: slices.DeleteFunc(ids, func(id uint) bool { return !touched[id] }),
	}, nil
}
