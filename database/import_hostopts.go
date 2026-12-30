package database

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/util/common"

	"gorm.io/gorm"
)

// An uploaded database is written by whoever made the file, not by the
// operator who restores it, and the restart that follows an import starts the
// core on it without anyone having looked at it. sing-box options that start a
// program, serve a host directory or write files must not come from the file:
// they are removed from the imported rows, and the operator can put them back
// by hand after the restore. Options the operator saves later are untouched.
var (
	// torHostOptions start a program (executable_path, with extra_args) or
	// write files (data_directory, a Log line in torrc).
	torHostOptions = []string{"executable_path", "extra_args", "data_directory", "torrc"}
	// endpointHostOptions run a wrapper program (OpenConnect csd/hip/tncc),
	// open a shell to the tailnet (Tailscale ssh_server) or pick where state
	// and received files are written.
	endpointHostOptions = []string{"wrapper_path", "ssh_server", "state_directory", "taildrop_directory"}
	// tlsHostOptions: ACME writes the issued certificates into data_directory.
	tlsHostOptions = []string{"data_directory"}
	// serviceHostOptions: ssm-api deletes what it cannot read at cache_path and
	// writes its own file there.
	serviceHostOptions = []string{"cache_path"}
	// dashboardHostOptions: the api service replaces the directory at path with
	// the archive it downloads from download_url.
	dashboardHostOptions = []string{"path", "download_url"}
	// configHostOptions are paths of the base config whose files sing-box
	// creates, appends to or downloads and unpacks an archive into. A list on
	// the way is followed into each of its objects.
	configHostOptions = [][]string{
		{"log", "output"},
		{"experimental", "cache_file", "path"},
		{"experimental", "clash_api", "external_ui"},
		{"experimental", "clash_api", "external_ui_download_url"},
		{"experimental", "clash_api", "external_ui_download_detour"},
		{"ntp", "write_to_system"},
		{"certificate_providers", "data_directory"},
		{"network_namespaces", "pid_file"},
	}
)

// stripImportedHostOptions removes the options above from the database that
// was just imported, and returns a description of each removal.
func stripImportedHostOptions(tx *gorm.DB) ([]string, error) {
	var removed []string
	// A backup cannot opt a different installation into recording destinations
	// on disk. The history file itself is never part of the settings backup.
	reset := tx.Model(&model.Setting{}).Where("key = ? AND value <> ?", "accessHistoryDisk", "false").Update("value", "false")
	if reset.Error != nil {
		return nil, reset.Error
	}
	if reset.RowsAffected > 0 {
		removed = append(removed, "settings.accessHistoryDisk")
	}
	// clean runs strip on the JSON object held in one column of one row and
	// stores what is left. An object with a repeated key is stored as it was read
	// even when nothing was removed: here the last value counts, but sing-box
	// merges them, and an option of the first one would reach it unseen.
	clean := func(row interface{}, id uint, column string, raw []byte, what string, strip func(map[string]interface{}) []string) error {
		if len(raw) == 0 {
			return nil
		}
		if !json.Valid(raw) {
			return common.NewErrorf("Error reading %s: invalid JSON", what)
		}
		var object map[string]interface{}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&object); err != nil {
			return common.NewErrorf("Error reading %s: %v", what, err)
		}
		if object == nil {
			return nil
		}
		keys := strip(object)
		if len(keys) == 0 {
			tokens := json.NewDecoder(bytes.NewReader(raw))
			tokens.UseNumber()
			if !hasRepeatedKey(tokens) {
				return nil
			}
		}
		out, err := json.MarshalIndent(object, "", "  ")
		if err != nil {
			return err
		}
		// Passed as text for the text column of settings, as bytes for the rest.
		var value interface{} = out
		if _, ok := row.(*model.Setting); ok {
			value = string(out)
		}
		if err := tx.Model(row).Where("id = ?", id).Update(column, value).Error; err != nil {
			return err
		}
		if len(keys) == 0 {
			keys = []string{"duplicate JSON keys"}
		}
		sort.Strings(keys)
		found := what + ": " + strings.Join(keys, ", ")
		logger.Warning("import: removed or reset ", found, " (set it again by hand if it is wanted)")
		removed = append(removed, found)
		return nil
	}

	// Every outbound, not only those of type tor: a "type" among the options
	// takes the place of the one in the column when the config is built.
	// Before migrations, older backups can lack tables or store JSON as TEXT.
	var outbounds []model.Outbound
	if tx.Migrator().HasTable(&model.Outbound{}) {
		if err := tx.Select("id,tag,CAST(options AS BLOB) AS options").Find(&outbounds).Error; err != nil {
			return nil, common.NewErrorf("Error reading outbounds: %v", err)
		}
	}
	for _, outbound := range outbounds {
		if err := clean(&model.Outbound{}, outbound.Id, "options", outbound.Options, "outbound "+outbound.Tag, func(options map[string]interface{}) []string {
			return dropKeys(options, torHostOptions, true)
		}); err != nil {
			return nil, err
		}
	}

	var endpoints []model.Endpoint
	if tx.Migrator().HasTable(&model.Endpoint{}) {
		if err := tx.Select("id,tag,CAST(options AS BLOB) AS options").Find(&endpoints).Error; err != nil {
			return nil, common.NewErrorf("Error reading endpoints: %v", err)
		}
	}
	for _, endpoint := range endpoints {
		if err := clean(&model.Endpoint{}, endpoint.Id, "options", endpoint.Options, "endpoint "+endpoint.Tag, func(options map[string]interface{}) []string {
			return dropKeys(options, append(endpointHostOptions, tlsHostOptions...), true)
		}); err != nil {
			return nil, err
		}
	}

	if tx.Migrator().HasTable(&model.DnsServer{}) {
		var servers []model.DnsServer
		if err := tx.Select("id,tag,CAST(options AS BLOB) AS options").Find(&servers).Error; err != nil {
			return nil, err
		}
		for _, server := range servers {
			if err := clean(&model.DnsServer{}, server.Id, "options", server.Options, "DNS server "+server.Tag, func(options map[string]interface{}) []string {
				return dropKeys(options, tlsHostOptions, true)
			}); err != nil {
				return nil, err
			}
		}
	}

	var tlsRows []model.Tls
	if tx.Migrator().HasTable(&model.Tls{}) {
		if err := tx.Select("id,name,CAST(server AS BLOB) AS server").Find(&tlsRows).Error; err != nil {
			return nil, common.NewErrorf("Error reading tls: %v", err)
		}
	}
	for _, row := range tlsRows {
		if err := clean(&model.Tls{}, row.Id, "server", row.Server, "tls "+row.Name, func(server map[string]interface{}) []string {
			return dropKeys(server, tlsHostOptions, true)
		}); err != nil {
			return nil, err
		}
	}

	// Inbounds and services may carry a tls of their own among the options, and
	// it takes the place of the tls row.
	var inbounds []model.Inbound
	if tx.Migrator().HasTable(&model.Inbound{}) {
		if err := tx.Select("id,tag,CAST(options AS BLOB) AS options").Find(&inbounds).Error; err != nil {
			return nil, common.NewErrorf("Error reading inbounds: %v", err)
		}
	}
	for _, inbound := range inbounds {
		if err := clean(&model.Inbound{}, inbound.Id, "options", inbound.Options, "inbound "+inbound.Tag, func(options map[string]interface{}) []string {
			keys := dropKeys(options, tlsHostOptions, true)
			// An inline type may override the column. Check every inbound.
			for key, value := range options {
				if strings.EqualFold(key, "masquerade") && fileMasquerade(value) {
					delete(options, key)
					keys = append(keys, key)
				}
			}
			return keys
		}); err != nil {
			return nil, err
		}
	}

	var services []model.Service
	if tx.Migrator().HasTable(&model.Service{}) {
		if err := tx.Select("id,tag,CAST(options AS BLOB) AS options").Find(&services).Error; err != nil {
			return nil, common.NewErrorf("Error reading services: %v", err)
		}
	}
	for _, service := range services {
		if err := clean(&model.Service{}, service.Id, "options", service.Options, "service "+service.Tag, func(options map[string]interface{}) []string {
			return stripService(options, service.Id)
		}); err != nil {
			return nil, err
		}
	}

	// Nothing in the table keeps a file from holding the key twice.
	var configs []model.Setting
	if err := tx.Where("key = ?", "config").Find(&configs).Error; err != nil {
		return nil, common.NewErrorf("Error reading config: %v", err)
	}
	for _, config := range configs {
		if err := clean(&model.Setting{}, config.Id, "value", []byte(config.Value), "config", func(base map[string]interface{}) []string {
			var keys []string
			for _, path := range configHostOptions {
				if deletePath(base, path) {
					keys = append(keys, strings.Join(path, "."))
				}
			}
			return keys
		}); err != nil {
			return nil, err
		}
	}
	return removed, nil
}

// Hysteria2 accepts both a URL and a typed object. A proxy or fixed
// response can safely stay, even when its contents mention a file URL.
func fileMasquerade(value any) bool {
	switch v := value.(type) {
	case string:
		scheme, _, found := strings.Cut(v, ":")
		return found && strings.EqualFold(scheme, "file")
	case map[string]any:
		for key, field := range v {
			if kind, ok := field.(string); ok && strings.EqualFold(key, "type") && strings.EqualFold(kind, "file") {
				return true
			}
		}
	}
	return false
}

// stripService removes the host options of one service, whatever its type.
func stripService(options map[string]interface{}, id uint) []string {
	keys := dropKeys(options, serviceHostOptions, false)
	keys = append(keys, dropKeys(options, tlsHostOptions, true)...)
	// derp creates the file at config_path when there is none, and does not
	// start without the option: it gets a name in the working directory, where
	// the other services write when they are given no path.
	if len(dropKeys(options, []string{"config_path"}, false)) > 0 {
		options["config_path"] = fmt.Sprintf("derp-%d.json", id)
		keys = append(keys, "config_path")
	}
	for key, value := range options {
		if !strings.EqualFold(key, "dashboard") {
			continue
		}
		switch dashboard := value.(type) {
		case string: // short for enabled, at this path
			options[key] = true
			keys = append(keys, "dashboard path")
		case map[string]interface{}:
			for _, name := range dropKeys(dashboard, dashboardHostOptions, false) {
				keys = append(keys, "dashboard "+name)
			}
		}
	}
	return keys
}

// hasRepeatedKey reports whether an object of the next JSON value names a key
// more than once. The value is one that was already read without an error.
func hasRepeatedKey(decoder *json.Decoder) bool {
	token, err := decoder.Token()
	if err != nil {
		return false
	}
	open, ok := token.(json.Delim)
	if !ok {
		return false
	}
	repeated := false
	seen := map[string]bool{}
	for decoder.More() {
		if open == '{' {
			key, err := decoder.Token()
			if err != nil {
				return repeated
			}
			name, _ := key.(string)
			repeated = repeated || seen[name]
			seen[name] = true
		}
		if hasRepeatedKey(decoder) {
			repeated = true
		}
	}
	_, _ = decoder.Token() // the closing bracket
	return repeated
}

// dropKeys deletes the named keys from a JSON object, at the top level or, with
// deep, at any depth (names compared case-insensitively, as sing-box decodes
// them), and returns the keys it removed.
func dropKeys(object map[string]interface{}, names []string, deep bool) []string {
	var removed []string
	var walk func(interface{})
	walk = func(value interface{}) {
		switch v := value.(type) {
		case map[string]interface{}:
			for key, nested := range v {
				if slices.ContainsFunc(names, func(name string) bool { return strings.EqualFold(key, name) }) {
					delete(v, key)
					removed = append(removed, key)
				} else if deep {
					walk(nested)
				}
			}
		case []interface{}:
			for _, item := range v {
				walk(item)
			}
		}
	}
	walk(object)
	return removed
}

// deletePath removes the value at path from m and reports whether there was
// one. Keys are matched case-insensitively at every level, as sing-box reads
// them, and every spelling found is followed, into each object of a list too.
func deletePath(m map[string]interface{}, path []string) bool {
	found := false
	for key, value := range m {
		if !strings.EqualFold(key, path[0]) {
			continue
		}
		if len(path) == 1 {
			delete(m, key)
			found = true
			continue
		}
		items, ok := value.([]interface{})
		if !ok {
			items = []interface{}{value}
		}
		for _, item := range items {
			if next, ok := item.(map[string]interface{}); ok && deletePath(next, path[1:]) {
				found = true
			}
		}
	}
	return found
}
