package sub

import (
	"slices"
	"sync"

	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/service"
)

// The JSON template's outbound_groups: selectors and urltests the operator
// writes once, resolved per subscriber the way the Clash template's
// proxy-groups are (buildProxyGroups) -- "all" for every selectable route, a
// filter regex to pick routes by tag. The subscriber's sing-box has neither:
// both are expanded here, and filter is never sent (service.SubOutboundGroup's
// Config leaves it out), since sing-box rejects the whole config on a field it
// does not know.
//
// One template serves every subscriber, and each has its own routes, so what
// one of them lacks is skipped rather than failing their fetch: "auto" for a
// subscriber with no routes, a default naming a route they do not have. The
// first is expected and logged at debug only; the second may also be a typo
// the save could not tell from a route name, so it is warned about, once per
// group and name rather than on every fetch. The group itself always
// ships: rules and route.final may name it, and a missing tag there would fail
// the config just the same.

// templateOutboundGroups reads outbound_groups off the parsed template. Save
// refuses a bad one (service.ValidateSubJsonExt), so an error here means the
// row was written some other way; there is no partial answer -- rules name the
// groups -- so the fetch fails and says why.
func templateOutboundGroups(template map[string]interface{}) ([]service.SubOutboundGroup, error) {
	value, ok := template["outbound_groups"]
	if !ok {
		return nil, nil
	}
	return service.ParseSubOutboundGroups(value)
}

// groupTags are the tags the groups will take, for uniqueOutboundTags to
// reserve: a route named like a group is renamed, as one named like "proxy" is.
func groupTags(groups []service.SubOutboundGroup) []string {
	tags := make([]string, len(groups))
	for i, group := range groups {
		tags[i] = group.Tag
	}
	return tags
}

// appendOutboundGroups adds the template's groups after every other outbound.
// routes are the subscriber's selectable tags (groupMembers), which is what
// "all" and filter choose from.
func appendOutboundGroups(outbounds []map[string]interface{}, groups []service.SubOutboundGroup, routes []string) []map[string]interface{} {
	if len(groups) == 0 {
		return outbounds
	}
	known := make(map[string]bool, len(outbounds)+len(groups))
	for _, outbound := range outbounds {
		if tag, ok := outbound["tag"].(string); ok {
			known[tag] = true
		}
	}
	for _, group := range groups {
		known[group.Tag] = true
	}
	for _, group := range groups {
		var members []string
		for _, member := range expandAllProxyTag(group.Members, routes) {
			if known[member] {
				members = append(members, member)
			} else {
				// Only "auto" can be missing (ParseSubOutboundGroups refuses
				// any other unknown name): addDefaultOutbounds only builds it
				// when there is something to test.
				logger.Debug("sub: outbound group ", group.Tag, ": skipping ", member, ", not in this subscription")
			}
		}
		var matched []string
		if group.Filter != "" {
			matched = filteredProxyTags(routes, group.Filter)
		}
		// Also drops the repeats of a member written twice or matched again.
		members = appendProxyNames(members, matched)

		config := make(map[string]interface{}, len(group.Config)+1)
		if len(members) == 0 {
			// Nothing to pick from or to test: a selector over direct keeps
			// the tag alive for the rules that route to it, as
			// addDefaultOutbounds does for "proxy".
			config["type"] = "selector"
			config["tag"] = group.Tag
			config["outbounds"] = []string{"direct"}
			outbounds = append(outbounds, config)
			continue
		}
		for key, value := range group.Config {
			config[key] = value
		}
		config["outbounds"] = members
		if group.Default != "" {
			if slices.Contains(members, group.Default) {
				config["default"] = group.Default
			} else {
				// sing-box refuses a default outside the group.
				delete(config, "default")
				warnDefaultOnce(group.Tag, group.Default)
			}
		}
		outbounds = append(outbounds, config)
	}
	return outbounds
}

// defaultsWarned holds the group/default pairs already warned about.
var defaultsWarned sync.Map

func warnDefaultOnce(group, def string) {
	if _, seen := defaultsWarned.LoadOrStore(group+"\x00"+def, struct{}{}); seen {
		logger.Debug("sub: outbound group ", group, ": default ", def, " is not in this subscription")
		return
	}
	logger.Warning("sub: outbound group ", group, ": default ", def,
		" is not in this subscription, so it is left out; if no subscriber has a route by that name, it is a typo")
}
