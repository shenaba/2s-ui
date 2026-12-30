package api

import (
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/shenaba/2s-ui/service"

	"github.com/gin-gonic/gin"
)

// Only a logged-in panel operator can initiate a push. The browser names
// existing records; it cannot supply a destination URL, token or policy.
func (a *APIHandler) applyOutboundToNode(c *gin.Context) {
	nodeID, nodeErr := strconv.ParseUint(c.PostForm("nodeId"), 10, strconv.IntSize)
	outboundID, outErr := strconv.ParseUint(c.PostForm("outboundId"), 10, strconv.IntSize)
	includeRules, rulesErr := strconv.ParseBool(c.PostForm("includeRules"))
	if nodeErr != nil || nodeID == 0 || outErr != nil || outboundID == 0 || rulesErr != nil {
		jsonObj(c, nil, errors.New("expected nodeId, outboundId and includeRules"))
		return
	}
	changed, err := a.NodeSyncService.ApplyOutboundToNode(uint(nodeID), uint(outboundID), includeRules)
	jsonObj(c, gin.H{"changed": changed}, err)
}

func (a *APIHandler) applyWireGuardRoutesToNode(c *gin.Context) {
	nodeID, nodeErr := strconv.ParseUint(c.PostForm("nodeId"), 10, strconv.IntSize)
	endpointID, epErr := strconv.ParseUint(c.PostForm("endpointId"), 10, strconv.IntSize)
	if nodeErr != nil || nodeID == 0 || epErr != nil || endpointID == 0 {
		jsonObj(c, nil, errors.New("expected nodeId and endpointId"))
		return
	}
	changed, err := a.NodeSyncService.ApplyWireGuardRoutesToNode(uint(nodeID), uint(endpointID))
	jsonObj(c, gin.H{"changed": changed}, err)
}

func decodeNodePolicy(c *gin.Context, policy any) bool {
	decoder := json.NewDecoder(strings.NewReader(c.PostForm("data")))
	decoder.DisallowUnknownFields()
	if decoder.Decode(policy) != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		jsonObj(c, nil, errors.New("invalid outbound policy"))
		return false
	}
	return true
}

// A token-authenticated node applies a policy locally and never forwards it.
func (a *APIv2Handler) applyOutboundPolicy(c *gin.Context, actor string) {
	var policy service.OutboundPolicy
	if !decodeNodePolicy(c, &policy) {
		return
	}
	changed, err := a.ConfigService.ApplyOutboundPolicy(policy, actor)
	jsonObj(c, gin.H{"changed": changed}, err)
}

func (a *APIv2Handler) applyWireGuardRoutes(c *gin.Context, actor string) {
	var routes service.WireGuardRoutes
	if !decodeNodePolicy(c, &routes) {
		return
	}
	changed, err := a.ConfigService.ApplyWireGuardRoutes(routes, actor)
	jsonObj(c, gin.H{"changed": changed}, err)
}
