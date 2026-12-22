package service

import (
	"bytes"
	"encoding/json"
)

// redactEndpointAudit keeps endpoint diagnostics useful without writing a
// second credential store into change history. Its input is the successful
// new/edit payload; delete audits contain only the endpoint tag.
func redactEndpointAudit(data json.RawMessage) json.RawMessage {
	var payload map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&payload); err != nil || payload == nil {
		// Do not fall back to an unredacted copy if an audit payload cannot
		// be projected; the actor, action and object name remain on the row.
		return json.RawMessage("{}")
	}
	mask := func(obj map[string]any, keys ...string) {
		for _, key := range keys {
			if _, exists := obj[key]; exists {
				obj[key] = "***"
			}
		}
	}
	maskItems := func(raw any, keys ...string) {
		if items, ok := raw.([]any); ok {
			for _, item := range items {
				if obj, ok := item.(map[string]any); ok {
					mask(obj, keys...)
				}
			}
		}
	}

	// WireGuard/WARP, OpenVPN, OpenConnect and Tailscale put these fields at
	// their endpoint root. Usernames, paths and public keys remain visible.
	mask(payload, "private_key", "static_key", "password", "cookie", "auth_key")
	maskItems(payload["users"], "password")
	maskItems(payload["peers"], "pre_shared_key")
	if ext, ok := payload["ext"].(map[string]any); ok {
		mask(ext, "access_token", "license_key")
		maskItems(ext["keys"], "private_key", "pre_shared_key")
	}
	if tls, ok := payload["tls"].(map[string]any); ok {
		mask(tls, "key", "client_key", "client_key_password")
		if wrap, ok := tls["control_wrap"].(map[string]any); ok {
			mask(wrap, "key")
		}
	}

	redacted, err := json.Marshal(payload)
	if err != nil {
		return json.RawMessage("{}")
	}
	return redacted
}
