package service

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// ApplyOutboundToNode sends one saved policy on explicit request. It is
// independent of the periodic client reconciliation and its dirty flag.
func (s *NodeSyncService) ApplyOutboundToNode(nodeID, outboundID uint, includeRules bool) (bool, error) {
	return s.pushNodePolicy(nodeID, "applyOutboundPolicy", func() (any, error) {
		return (&ConfigService{}).OutboundPolicyForNode(outboundID, includeRules)
	})
}

// ApplyWireGuardRoutesToNode uses a separate action so an older node will
// reject the request without ever treating the endpoint as an outbound.
func (s *NodeSyncService) ApplyWireGuardRoutesToNode(nodeID, endpointID uint) (bool, error) {
	return s.pushNodePolicy(nodeID, "applyWireGuardRoutes", func() (any, error) {
		return (&ConfigService{}).WireGuardRoutesForNode(endpointID)
	})
}

func (s *NodeSyncService) pushNodePolicy(nodeID uint, action string, load func() (any, error)) (bool, error) {
	node, err := s.getNodeById(nodeID)
	if err != nil || !node.Enable || node.Token == "" {
		return false, errors.New("select an enabled node with an API token")
	}
	// Policies can include upstream credentials. Require either the
	// system trust store or the node's configured certificate pin.
	u, err := url.Parse(nodeApiURL(node, action))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || (node.Insecure && normalizeCertPin(node.CertPin) == "") {
		return false, errors.New("applying an outbound requires verified HTTPS or a certificate pin")
	}
	policy, err := load()
	if err != nil {
		return false, err
	}
	data, err := json.Marshal(policy)
	if err != nil {
		return false, errPolicyData
	}
	client := nodePushClient(node)
	defer closeIdle(client)
	// A redirect could otherwise forward the token and the entire POST body.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	obj, err := s.nodePost(node, client, action, url.Values{"data": {string(data)}})
	if err != nil {
		// nodePost includes remote error text. Only relay our known errors
		// since the remote could have echoed back part of the request.
		// Older apiv2 handlers use "failed: unknown action" with variable
		// whitespace. A 404 can also indicate an incorrect panel path.
		message := strings.Join(strings.Fields(err.Error()), " ")
		switch message {
		case "failed: unknown action: " + action, "unknown action: " + action:
			return false, errors.New("this node does not support the selected policy. Upgrade the node panel to match the master")
		case "HTTP 404 from node panel":
			return false, errors.New("outbound policy API not found. Check the node panel path and upgrade both panels")
		}
		for _, known := range []error{errPolicyTarget, errWireGuardTarget, errPolicyRules, errPolicyUsers, errPolicyTLS, errPolicyData, errPolicyConfig, errPolicySave, errPolicyCredentials} {
			if message == known.Error() {
				return false, known
			}
		}
		return false, errors.New("node rejected the policy or could not be reached. Check TLS, the API token and that both panels support outbound policies")
	}
	var result struct {
		Changed *bool `json:"changed"`
	}
	if json.Unmarshal(obj, &result) != nil || result.Changed == nil {
		return false, errors.New("unexpected outbound policy response from node")
	}
	return *result.Changed, nil
}
