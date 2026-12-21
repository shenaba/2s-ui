package sub

import (
	"encoding/json"
	"strings"

	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/util"
)

type Link struct {
	Type   string `json:"type"`
	Remark string `json:"remark"`
	Uri    string `json:"uri"`
}

type LinkService struct {
	// Tests can supply a provider body without weakening URL policy or using DNS.
	// Production uses the zero value, which always uses the protected client.
	fetchExternalLink func(string) string
}

func (s *LinkService) externalLink(uri string) string {
	if s.fetchExternalLink != nil {
		return s.fetchExternalLink(uri)
	}
	return util.GetExternalLink(uri)
}

func (s *LinkService) externalSub(uri string, clash bool) ([]map[string]interface{}, error) {
	if s.fetchExternalLink != nil {
		return util.ParseExternalSubBody(s.fetchExternalLink(uri), clash)
	}
	if clash {
		return util.GetExternalSubForClash(uri)
	}
	return util.GetExternalSub(uri)
}

func (s *LinkService) GetLinks(linkJson *json.RawMessage, types string, clientInfo string) []string {
	expanded := s.GetLinkList(linkJson, types, clientInfo)
	var result []string
	for _, link := range expanded {
		result = append(result, link.Uri)
	}
	return result
}

// GetLinkList is GetLinks with the remarks kept.
//
// The remark is what a link is called on screen -- it names the inbound the
// link belongs to -- and any caller offering one link at a time needs it to
// label the choice. A remote subscription expands into several links that share
// the stored entry's remark, since the remote gives no per-link name here.
func (s *LinkService) GetLinkList(linkJson *json.RawMessage, types string, clientInfo string) []Link {
	links := []Link{}
	var result []Link
	err := json.Unmarshal(*linkJson, &links)
	if err != nil {
		return nil
	}
	for _, link := range links {
		switch link.Type {
		case "external":
			result = append(result, link)
		case "sub":
			subLinks := s.externalLink(link.Uri)
			uris, err := util.ExternalSubLinkURIs(subLinks)
			if err != nil {
				logger.Warning("sub: Error getting external links:", err)
				continue
			}
			for _, uri := range uris {
				result = append(result, Link{Type: link.Type, Remark: link.Remark, Uri: uri})
			}
		case "local":
			if types == "all" {
				result = append(result, Link{
					Type:   link.Type,
					Remark: link.Remark,
					Uri:    s.addClientInfo(util.DropQuicLinkFingerprint(link.Uri), clientInfo),
				})
			}
		}
	}
	return result
}

func (s *LinkService) GetExternalOutbounds(linkJson *json.RawMessage) ([]map[string]interface{}, []string) {
	return s.getExternalOutbounds(linkJson, util.GetOutbound, func(uri string) ([]map[string]interface{}, error) {
		return s.externalSub(uri, false)
	})
}

// GetExternalOutboundsForClash is GetExternalOutbounds for the Clash export:
// external vless links on Xray's XHTTP transport keep it (see
// util.GetOutboundForClash), where the sing-box JSON export has to drop it.
func (s *LinkService) GetExternalOutboundsForClash(linkJson *json.RawMessage) ([]map[string]interface{}, []string) {
	return s.getExternalOutbounds(linkJson, util.GetOutboundForClash, func(uri string) ([]map[string]interface{}, error) {
		return s.externalSub(uri, true)
	})
}

func (s *LinkService) getExternalOutbounds(
	linkJson *json.RawMessage,
	parseLink func(string, int) (*map[string]interface{}, string, error),
	parseSub func(string) ([]map[string]interface{}, error),
) ([]map[string]interface{}, []string) {
	links := []Link{}
	err := json.Unmarshal(*linkJson, &links)
	if err != nil {
		return nil, nil
	}

	var outbounds []map[string]interface{}
	var tags []string

	for _, link := range links {
		switch link.Type {
		case "external":
			outbound, tag, err := parseLink(link.Uri, 0)
			if err == nil && outbound != nil && len(tag) > 0 {
				outbounds = append(outbounds, *outbound)
				tags = append(tags, tag)
			}
		case "sub":
			subOutbounds, err := parseSub(link.Uri)
			if err != nil {
				logger.Warning("sub: Error getting external sub:", err)
				continue
			}
			for _, outbound := range subOutbounds {
				if tag, _ := outbound["tag"].(string); len(tag) > 0 {
					outbounds = append(outbounds, outbound)
					tags = append(tags, tag)
				}
			}
		}
	}

	// Tag uniqueness is settled by uniqueOutboundTags once every source has been
	// merged: deduping only within the links here left collisions against the
	// inbound-derived tags unnoticed.
	return outbounds, tags
}

func (s *LinkService) addClientInfo(uri string, clientInfo string) string {
	if len(clientInfo) == 0 {
		return uri
	}
	protocol := strings.Split(uri, "://")
	if len(protocol) < 2 {
		return uri
	}
	switch protocol[0] {
	case "vmess":
		var vmessJson map[string]interface{}
		config, err := util.B64StrToByte(protocol[1])
		if err != nil {
			logger.Warning("sub: Error decoding vmess content:", err)
			return uri
		}
		err = json.Unmarshal(config, &vmessJson)
		if err != nil {
			logger.Warning("sub: Error decoding vmess content:", err)
			return uri
		}
		// A vmess link carrying no "ps", or one whose "ps" is not a string, used
		// to panic here and take down the whole subscription response.
		//
		// So did a payload that decodes to JSON null or to anything else that
		// is not an object: that yields a nil map, and the write below is a
		// write, not an assertion. The two branches above already hand back an
		// unreadable link untouched; this is the third shape of unreadable.
		if vmessJson == nil {
			logger.Warning("sub: vmess content is not an object, leaving the link as it is")
			return uri
		}
		ps, _ := vmessJson["ps"].(string)
		vmessJson["ps"] = ps + clientInfo
		result, err := json.MarshalIndent(vmessJson, "", "  ")
		if err != nil {
			logger.Warning("sub: Error decoding vmess + clientInfo content:", err)
			return uri
		}
		return "vmess://" + util.ByteToB64Str(result)
	default:
		return uri + clientInfo
	}
}
