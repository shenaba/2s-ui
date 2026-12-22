package util

// MixedProxyCredentials returns the single account shared by a mixed
// listener's SOCKS and HTTP frontends. Prefer the dedicated mixed account;
// older panel rows may only contain SOCKS and HTTP configurations.
// A legacy row with two different passwords must not grant both.
func MixedProxyCredentials(mixed, socks, http map[string]interface{}) map[string]interface{} {
	valid := func(cfg map[string]interface{}) bool {
		username, _ := cfg["username"].(string)
		_, passwordSet := cfg["password"].(string)
		return username != "" && passwordSet
	}
	if mixed != nil {
		if valid(mixed) {
			return mixed
		}
		return nil
	}
	if valid(socks) {
		return socks
	}
	if valid(http) {
		return http
	}
	return nil
}
