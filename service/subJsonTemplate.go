package service

// Checks on the JSON subscription template (subJsonExt) that need more than
// "is it JSON": the keys whose shape sing-box itself would reject on the
// subscriber's device, where nobody can read the error.
//
// The template is checked twice, for different reasons. ValidateSubJsonExt runs
// at save, so a mistake is refused while the operator is still looking at it.
// The parsers below run again on every subscription fetch (sub/jsonService.go),
// because a stored template can predate a check -- a key that used to be
// ignored, a DB import -- and the fetch has to decide what to do with it.

import (
	"bytes"
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/sagernet/sing-box/option"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/util/common"
	"gorm.io/gorm"
)

// subJsonExtUnchanged reports whether raw says what the stored template says.
// Compared as JSON, not as text: the settings page re-indents a template it
// loads, so an untouched one comes back with different whitespace.
func subJsonExtUnchanged(tx *gorm.DB, raw string) bool {
	var stored model.Setting
	if tx.Where("key = ?", "subJsonExt").First(&stored).Error != nil {
		return false
	}
	if strings.TrimSpace(stored.Value) == raw {
		return true
	}
	var a, b interface{}
	if json.Unmarshal([]byte(stored.Value), &a) != nil || json.Unmarshal([]byte(raw), &b) != nil {
		return false
	}
	return reflect.DeepEqual(a, b)
}

// ValidateSubJsonExt refuses a template the subscription generator would
// either drop part of or turn into a config sing-box rejects.
func ValidateSubJsonExt(raw string) error {
	return ValidateSubJsonExtWithOptions(raw, false)
}

// ValidateSubJsonExtWithOptions validates raw using the effective
// subJsonNoDefGrp setting.
func ValidateSubJsonExtWithOptions(raw string, noDefGrp bool) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var template map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &template); err != nil {
		return common.NewErrorf("subJsonExt is not a JSON object: %v", err)
	}
	if _, err := ParseSubDomainResolver(template); err != nil {
		return err
	}
	_, err := ParseSubOutboundsWithOptions(template, noDefGrp)
	return err
}

// ParseSubDomainResolver returns the template's default_domain_resolver in the
// form route.default_domain_resolver takes: a DNS server tag, or an object with
// server plus options such as strategy. nil means none was given.
//
// The object form used to be dropped without a word (only a string was read),
// which quietly put dial fields back on dns.final.
//
// Either form has to name one of the template's own dns.servers: sing-box
// refuses to start on a resolver it cannot find ("default domain resolver not
// found"), and the settings page drops the dns section when its switch is
// turned off.
func ParseSubDomainResolver(template map[string]interface{}) (interface{}, error) {
	resolver, server, err := parseSubDomainResolver(template["default_domain_resolver"])
	if err != nil || resolver == nil {
		return nil, err
	}
	if !slices.Contains(subDNSServerTags(template), server) {
		return nil, common.NewErrorf("default_domain_resolver: %q is not one of the template's dns.servers", server)
	}
	return resolver, nil
}

// subDNSServerTags are the tags of the template's dns.servers.
func subDNSServerTags(template map[string]interface{}) []string {
	dns, _ := template["dns"].(map[string]interface{})
	servers, _ := dns["servers"].([]interface{})
	tags := make([]string, 0, len(servers))
	for _, server := range servers {
		if s, ok := server.(map[string]interface{}); ok {
			if tag, ok := s["tag"].(string); ok && tag != "" {
				tags = append(tags, tag)
			}
		}
	}
	return tags
}

func parseSubDomainResolver(value interface{}) (resolver interface{}, server string, err error) {
	switch resolver := value.(type) {
	case nil:
		return nil, "", nil
	case string:
		if resolver == "" {
			return nil, "", nil
		}
		return resolver, resolver, nil
	case map[string]interface{}:
		// sing-box's own decoder ignores fields it does not know, so a
		// misspelt strategy would quietly be no strategy at all.
		for key := range resolver {
			if !slices.Contains(domainResolverFields, key) {
				return nil, "", common.NewErrorf("invalid default_domain_resolver: unknown field %q", key)
			}
		}
		raw, err := json.Marshal(resolver)
		if err != nil {
			return nil, "", err
		}
		// It does require server and check strategy.
		var options option.DomainResolveOptions
		if err := json.Unmarshal(raw, &options); err != nil {
			return nil, "", common.NewErrorf("invalid default_domain_resolver: %v", err)
		}
		return resolver, options.Server, nil
	default:
		return nil, "", common.NewError("default_domain_resolver must be a DNS server tag or an object")
	}
}

// domainResolverFields are the JSON names option.DomainResolveOptions takes.
var domainResolverFields = jsonFieldNames(reflect.TypeFor[option.DomainResolveOptions]())

// jsonFieldNames lists a struct's JSON field names, embedded structs included.
func jsonFieldNames(t reflect.Type) []string {
	var names []string
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if field.Anonymous && name == "" && field.Type.Kind() == reflect.Struct {
			names = append(names, jsonFieldNames(field.Type)...)
		} else if name != "" && name != "-" {
			names = append(names, name)
		}
	}
	return names
}

// subGroupAll stands for every selectable route of the subscriber, as "all"
// does in the Clash template's proxy-groups (sub.expandAllProxyTag). It is
// matched in any case, as there, but always expanded: the Clash template only
// does so with subClashSprtAll on, a switch that exists for configs written
// before it, and this template has none.
const subGroupAll = "all"

// These built-ins always reserve their names, even when a subscriber has
// no routes and the generator omits "auto". When subJsonNoDefGrp is enabled,
// only "direct" is injected by default. Tags are case-sensitive.
var subInjectedTags = []string{"proxy", "auto", "direct"}
var subInjectedTagsNoDefGrp = []string{"direct"}

func injectedSubTags(noDefGrp bool) []string {
	if noDefGrp {
		return subInjectedTagsNoDefGrp
	}
	return subInjectedTags
}

const SubBlockOutboundTag = "block"

// A custom outbound owns the name even when referenced before its declaration.
// A rule or final can also name the built-in without any groups at all.
func usesSubBlockOutbound(template map[string]interface{}, members map[string][]string) bool {
	if _, custom := members[SubBlockOutboundTag]; custom {
		return false
	}
	if template["final"] == SubBlockOutboundTag {
		return true
	}
	for _, names := range members {
		if slices.Contains(names, SubBlockOutboundTag) {
			return true
		}
	}
	rules, _ := template["rules"].([]interface{})
	for _, entry := range rules {
		rule, _ := entry.(map[string]interface{})
		if rule["outbound"] == SubBlockOutboundTag {
			return true
		}
	}
	return false
}

// SubOutboundGroup is one entry of the template's outbound_groups: a sing-box
// selector or urltest whose members the generator resolves per subscriber, or
// a custom-tagged direct or block outbound passed through as written.
type SubOutboundGroup struct {
	Type string
	Tag  string
	// Members as written: other entries, the injected tags, or "all". A route
	// is picked by Filter, never by name: its tag is built per subscriber
	// (remarks, a "-2" for a collision), so a name in a shared template is a
	// typo nobody would see.
	Members []string
	// Filter adds every route whose tag matches it, after Members.
	Filter string
	// Default is the selector's preferred member, if any.
	Default string
	// Config is the entry as written, minus filter -- the sing-box options
	// (interval, tolerance, ...) are carried across untouched.
	Config map[string]interface{}
}

// ParseSubOutboundGroups checks a standalone outbound_groups value.
func ParseSubOutboundGroups(value interface{}) ([]SubOutboundGroup, error) {
	out, err := ParseSubOutbounds(map[string]interface{}{"outbound_groups": value})
	if err != nil {
		return nil, err
	}
	return out.Groups, nil
}

// SubOutbounds keeps the names used to validate selector defaults in sync
// with those the generator reserves before naming a subscriber's routes.
type SubOutbounds struct {
	Groups       []SubOutboundGroup
	ReservedTags []string
	InjectBlock  bool
}

// ParseSubOutbounds resolves the template's groups and built-ins at save
// and on every fetch. Only the generator knows which routes a subscriber has.
func ParseSubOutbounds(template map[string]interface{}) (*SubOutbounds, error) {
	return ParseSubOutboundsWithOptions(template, false)
}

// ParseSubOutboundsWithOptions resolves the template's groups and built-ins
// with default proxy/auto groups optionally disabled.
func ParseSubOutboundsWithOptions(template map[string]interface{}, noDefGrp bool) (*SubOutbounds, error) {
	injected := injectedSubTags(noDefGrp)
	var entries []interface{}
	if value, exists := template["outbound_groups"]; exists {
		var ok bool
		entries, ok = value.([]interface{})
		if !ok {
			return nil, common.NewError("outbound_groups must be an array")
		}
	}
	groups := make([]SubOutboundGroup, 0, len(entries))
	members := make(map[string][]string, len(entries))
	reserved := make([]string, 0, len(injected)+len(entries)+1)
	reserved = append(reserved, injected...)
	for i, entry := range entries {
		config, ok := entry.(map[string]interface{})
		if !ok {
			return nil, common.NewErrorf("outbound_groups[%d] must be an object", i)
		}
		group, err := parseSubOutboundGroup(config, injected)
		if err != nil {
			return nil, common.NewErrorf("outbound_groups[%d]: %v", i, err)
		}
		if group.Type == "direct" {
			_, server, err := parseSubDomainResolver(config["domain_resolver"])
			if err != nil {
				return nil, common.NewErrorf("outbound_groups[%d] domain_resolver: %v", i, err)
			}
			if server != "" && !slices.Contains(subDNSServerTags(template), server) {
				return nil, common.NewErrorf("outbound_groups[%d] domain_resolver: %q is not one of the template's dns.servers", i, server)
			}
		}
		if _, dup := members[group.Tag]; dup {
			return nil, common.NewErrorf("outbound_groups: duplicate tag %q", group.Tag)
		}
		members[group.Tag] = group.Members
		reserved = append(reserved, group.Tag)
		groups = append(groups, group)
	}
	for _, group := range groups {
		for _, member := range group.Members {
			_, isGroup := members[member]
			if !isGroup && !strings.EqualFold(member, subGroupAll) && member != SubBlockOutboundTag && !slices.Contains(injected, member) {
				if noDefGrp {
					return nil, common.NewErrorf("outbound_groups: group %q: member %q is not a group, direct, block or all; pick routes with filter", group.Tag, member)
				}
				return nil, common.NewErrorf("outbound_groups: group %q: member %q is not a group, proxy, auto, direct, block or all; pick routes with filter", group.Tag, member)
			}
		}
	}
	injectBlock := usesSubBlockOutbound(template, members)
	if injectBlock {
		reserved = append(reserved, SubBlockOutboundTag)
	}
	for _, group := range groups {
		if err := checkSubGroupDefault(group, reserved); err != nil {
			return nil, err
		}
	}
	if err := checkSubGroupCycles(groups, members); err != nil {
		return nil, err
	}
	return &SubOutbounds{Groups: groups, ReservedTags: reserved, InjectBlock: injectBlock}, nil
}

func parseSubOutboundGroup(config map[string]interface{}, injected []string) (SubOutboundGroup, error) {
	tag, _ := config["tag"].(string)
	if strings.TrimSpace(tag) == "" {
		return SubOutboundGroup{}, common.NewError("tag is required")
	}
	if slices.Contains(injected, tag) || strings.EqualFold(tag, subGroupAll) {
		return SubOutboundGroup{}, common.NewErrorf("tag %q is reserved", tag)
	}
	raw, err := json.Marshal(config)
	if err != nil {
		return SubOutboundGroup{}, err
	}
	// Strict, as sing-box is: an unknown field here would make the
	// subscriber's sing-box reject the whole config.
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	outboundType, _ := config["type"].(string)
	group := SubOutboundGroup{Type: outboundType, Tag: tag}
	switch outboundType {
	case "selector":
		var settings struct {
			Type   string `json:"type"`
			Tag    string `json:"tag"`
			Filter string `json:"filter"`
			option.SelectorOutboundOptions
		}
		err = decoder.Decode(&settings)
		group.Members, group.Filter, group.Default = settings.Outbounds, settings.Filter, settings.Default
	case "urltest":
		var settings struct {
			Type   string `json:"type"`
			Tag    string `json:"tag"`
			Filter string `json:"filter"`
			option.URLTestOutboundOptions
		}
		err = decoder.Decode(&settings)
		group.Members, group.Filter = settings.Outbounds, settings.Filter
	case "direct":
		var settings struct {
			Type string `json:"type"`
			Tag  string `json:"tag"`
			option.DirectOutboundOptions
		}
		err = decoder.Decode(&settings)
		if err == nil {
			// encoding/json does not run sing-box's UnmarshalJSONContext, and
			// direct.NewOutbound rejects these at startup on the subscriber.
			switch {
			case settings.Detour != "":
				err = common.NewError("detour is not supported in direct outbound")
			case settings.OverrideAddress != "" || settings.OverridePort != 0:
				err = common.NewError("override_address and override_port are not supported in direct outbound")
			case settings.ProxyProtocol != 0:
				err = common.NewError("proxy_protocol is not supported in direct outbound")
			}
		}
	case "block":
		var settings struct {
			Type string `json:"type"`
			Tag  string `json:"tag"`
			option.StubOptions
		}
		err = decoder.Decode(&settings)
	default:
		return SubOutboundGroup{}, common.NewErrorf("group %q: type must be selector, urltest, direct or block", tag)
	}
	if err != nil {
		return SubOutboundGroup{}, common.NewErrorf("group %q: %v", tag, err)
	}
	if group.Type == "selector" || group.Type == "urltest" {
		for _, member := range group.Members {
			if member == "" {
				return SubOutboundGroup{}, common.NewErrorf("group %q: empty member", tag)
			}
		}
		if len(group.Members) == 0 && group.Filter == "" {
			return SubOutboundGroup{}, common.NewErrorf("group %q: needs outbounds, a filter, or both", tag)
		}
		if group.Filter != "" {
			if _, err := regexp.Compile(group.Filter); err != nil {
				return SubOutboundGroup{}, common.NewErrorf("group %q: invalid filter: %v", tag, err)
			}
		}
	}
	group.Config = make(map[string]interface{}, len(config))
	for key, value := range config {
		if key != "filter" {
			group.Config[key] = value
		}
	}
	return group, nil
}

// checkSubGroupDefault refuses a default the group cannot hold. One that is not
// a member as written can only be a route, picked through all or filter:
// a group or an injected tag would have to be listed, a near miss of one is a
// typo, and with a filter alone the route has to match it.
func checkSubGroupDefault(group SubOutboundGroup, reserved []string) error {
	def := group.Default
	if def == "" || slices.Contains(group.Members, def) {
		return nil
	}
	notMember := common.NewErrorf("outbound_groups: group %q: default %q is not a member", group.Tag, def)
	hasAll := slices.ContainsFunc(group.Members, func(m string) bool { return strings.EqualFold(m, subGroupAll) })
	if !hasAll && group.Filter == "" {
		return notMember
	}
	for _, name := range reserved {
		if strings.EqualFold(def, name) {
			return notMember
		}
	}
	if !hasAll && !regexp.MustCompile(group.Filter).MatchString(def) {
		return common.NewErrorf("outbound_groups: group %q: default %q is not a member and does not match the filter", group.Tag, def)
	}
	return nil
}

// checkSubGroupCycles refuses groups that contain each other: sing-box refuses
// the cycle at start, and on the subscriber's device that is the whole config.
func checkSubGroupCycles(groups []SubOutboundGroup, members map[string][]string) error {
	const (
		visiting = 1
		done     = 2
	)
	state := make(map[string]int, len(groups))
	var visit func(tag string) error
	visit = func(tag string) error {
		switch state[tag] {
		case visiting:
			return common.NewErrorf("outbound_groups: group %q contains itself", tag)
		case done:
			return nil
		}
		next, isGroup := members[tag]
		if !isGroup {
			return nil
		}
		state[tag] = visiting
		for _, member := range next {
			if err := visit(member); err != nil {
				return err
			}
		}
		state[tag] = done
		return nil
	}
	for _, group := range groups {
		if err := visit(group.Tag); err != nil {
			return err
		}
	}
	return nil
}
