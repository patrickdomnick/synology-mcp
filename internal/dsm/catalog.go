// Package dsm implements a strictly read-only client for the Synology DSM web API.
package dsm

import (
	"slices"
	"strings"
)

// Param describes a parameter accepted by a catalogued DSM endpoint.
type Param struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Required    bool   `json:"required"`
	Default     string `json:"default,omitempty"`
	Description string `json:"description"`
}

// PaginationSpec describes offset/limit paging parameters for a list endpoint.
type PaginationSpec struct {
	OffsetParam  string `json:"offset_param"`
	LimitParam   string `json:"limit_param"`
	DefaultLimit int    `json:"default_limit"`
	MaxLimit     int    `json:"max_limit"`
	ResultKey    string `json:"result_key,omitempty"`
}

// Endpoint describes a single catalogued read-only DSM API method.
type Endpoint struct {
	API             string          `json:"api"`
	Method          string          `json:"method"`
	MinVersion      int             `json:"min_version"`
	MaxVersion      int             `json:"max_version"`
	DefaultVersion  int             `json:"default_version"`
	Path            string          `json:"path"`
	Category        string          `json:"category"`
	Summary         string          `json:"summary"`
	Description     string          `json:"description,omitempty"`
	Params          []Param         `json:"params,omitempty"`
	Pagination      *PaginationSpec `json:"pagination,omitempty"`
	NeedsAdmin      bool            `json:"needs_admin"`
	Unauthenticated bool            `json:"unauthenticated,omitempty"`
}

// DiscoveredAPI describes an API entry returned by SYNO.API.Info query=all.
type DiscoveredAPI struct {
	Name          string `json:"name"`
	Path          string `json:"path"`
	MinVersion    int    `json:"minVersion"`
	MaxVersion    int    `json:"maxVersion"`
	RequestFormat string `json:"requestFormat,omitempty"`
}

// catalog holds every read-only DSM (api, method) pair this server permits.
// Client.Call enforces this exact allowlist before sending any HTTP request.
var catalog = []Endpoint{
	// --- dsm ---
	{
		API:             "SYNO.API.Info",
		Method:          "query",
		MinVersion:      1,
		MaxVersion:      1,
		DefaultVersion:  1,
		Path:            "query.cgi",
		Category:        "dsm",
		Summary:         "List DSM APIs installed on this NAS and their version ranges",
		Description:     "Queries DSM's API registry. Pass query=\"all\" or a comma-separated list of API names.",
		Unauthenticated: true,
		Params: []Param{
			{Name: "query", Type: "string", Default: "all", Description: "Comma-separated API names or \"all\"."},
		},
	},
	{
		API:            "SYNO.DSM.Info",
		Method:         "getinfo",
		MinVersion:     2,
		MaxVersion:     2,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "dsm",
		Summary:        "Get basic DSM model, version, RAM, temperature, and uptime",
	},
	{
		API:            "SYNO.DSM.Network",
		Method:         "list",
		MinVersion:     2,
		MaxVersion:     2,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "dsm",
		Summary:        "List DSM hostname, DNS, gateway, and network interfaces",
	},

	// --- system ---
	{
		API:            "SYNO.Core.System",
		Method:         "info",
		MinVersion:     1,
		MaxVersion:     3,
		DefaultVersion: 3,
		Path:           "entry.cgi",
		Category:       "system",
		Summary:        "Get hardware, CPU, memory, firmware, temperature, and uptime details",
	},
	{
		API:            "SYNO.Core.System.Status",
		Method:         "get",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "system",
		Summary:        "Get system crash status and DSM upgrade readiness",
	},
	{
		API:            "SYNO.Core.System.SystemHealth",
		Method:         "get",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "system",
		Summary:        "Get overall system health status, interfaces, and active health rules",
	},
	{
		API:            "SYNO.Core.System.Utilization",
		Method:         "get",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "system",
		Summary:        "Get live CPU, memory, disk, space, network, and protocol utilization",
		Params: []Param{
			{Name: "type", Type: "string", Default: "current", Description: "Sample type (typically \"current\")."},
			{Name: "resource", Type: "json_array", Description: "Optional subset such as [\"cpu\",\"memory\",\"network\",\"disk\",\"space\"]."},
		},
	},
	{
		API:            "SYNO.Core.System.Process",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "system",
		Summary:        "List running OS processes with CPU and memory usage",
		Pagination:     &PaginationSpec{ResultKey: "process"},
	},
	{
		API:            "SYNO.Core.System.ProcessGroup",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "system",
		Summary:        "List process groups (systemd slices) and resource usage",
	},
	{
		API:            "SYNO.Core.Hardware.FanSpeed",
		Method:         "get",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "system",
		Summary:        "Get fan mode and cooling settings",
	},
	{
		API:            "SYNO.Core.Hardware.PowerRecovery",
		Method:         "get",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "system",
		Summary:        "Get AC power recovery and Wake-on-LAN settings",
	},
	{
		API:            "SYNO.Core.Hardware.PowerSchedule",
		Method:         "load",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "system",
		Summary:        "Get scheduled power-on and power-off tasks",
	},
	{
		API:            "SYNO.Core.ExternalDevice.UPS",
		Method:         "get",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "system",
		Summary:        "Get UPS connection status, battery charge, and runtime",
	},
	{
		API:            "SYNO.Core.ExternalDevice.Storage.USB",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "system",
		Summary:        "List connected USB storage devices",
	},

	// --- storage ---
	{
		API:            "SYNO.Storage.CGI.Storage",
		Method:         "load_info",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "storage",
		Summary:        "Get storage pools, volumes, disks, SMART status, and SSD caches",
	},

	// --- packages ---
	{
		API:            "SYNO.Core.Package",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "packages",
		Summary:        "List installed DSM packages and their running status",
		Pagination:     &PaginationSpec{ResultKey: "packages"},
		Params: []Param{
			{Name: "additional", Type: "json_array", Default: `["status","description","startable"]`, Description: "Extra package fields to include."},
		},
	},
	{
		API:            "SYNO.Core.Package.Server",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "packages",
		Summary:        "List available packages from Package Center feeds",
		Pagination:     &PaginationSpec{ResultKey: "packages"},
	},
	{
		API:            "SYNO.Core.Upgrade.Server",
		Method:         "check",
		MinVersion:     1,
		MaxVersion:     4,
		DefaultVersion: 4,
		Path:           "entry.cgi",
		Category:       "packages",
		Summary:        "Check whether a DSM system update is available",
	},
	{
		API:            "SYNO.Core.Upgrade.Setting",
		Method:         "get",
		MinVersion:     1,
		MaxVersion:     4,
		DefaultVersion: 4,
		Path:           "entry.cgi",
		Category:       "packages",
		Summary:        "Get DSM automatic update settings and schedule",
	},

	// --- files ---
	{
		API:            "SYNO.FileStation.Info",
		Method:         "get",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "files",
		Summary:        "Get File Station capabilities and current user info",
	},
	{
		API:            "SYNO.FileStation.List",
		Method:         "list_share",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "files",
		Summary:        "List shared folders visible via File Station",
		Pagination:     &PaginationSpec{OffsetParam: "offset", LimitParam: "limit", DefaultLimit: 50, MaxLimit: 200, ResultKey: "shares"},
		Params: []Param{
			{Name: "offset", Type: "integer", Default: "0", Description: "Number of shares to skip."},
			{Name: "limit", Type: "integer", Default: "50", Description: "Maximum number of shares to return."},
			{Name: "additional", Type: "json_array", Description: "Optional fields such as [\"real_path\",\"size\",\"owner\",\"time\",\"perm\",\"volume_status\"]."},
		},
	},
	{
		API:            "SYNO.FileStation.List",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "files",
		Summary:        "List files and directories inside a File Station folder",
		Pagination:     &PaginationSpec{OffsetParam: "offset", LimitParam: "limit", DefaultLimit: 100, MaxLimit: 500, ResultKey: "files"},
		Params: []Param{
			{Name: "folder_path", Type: "string", Required: true, Description: "Shared folder path starting with \"/\" (for example \"/docker\")."},
			{Name: "offset", Type: "integer", Default: "0", Description: "Number of entries to skip."},
			{Name: "limit", Type: "integer", Default: "100", Description: "Maximum number of entries to return."},
			{Name: "sort_by", Type: "string", Description: "Field to sort by (name, size, user, group, mtime, atime, ctime, crtime, posix, type)."},
			{Name: "sort_direction", Type: "string", Description: "asc or desc."},
			{Name: "pattern", Type: "string", Description: "Optional glob filter such as \"*.log\"."},
			{Name: "filetype", Type: "string", Description: "file, dir, or all."},
			{Name: "additional", Type: "json_array", Description: "Optional fields such as [\"size\",\"time\",\"owner\",\"perm\",\"type\"]."},
		},
	},
	{
		API:            "SYNO.FileStation.Favorite",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "files",
		Summary:        "List File Station favorite folders",
		Pagination:     &PaginationSpec{OffsetParam: "offset", LimitParam: "limit", DefaultLimit: 50, MaxLimit: 200, ResultKey: "favorites"},
	},
	{
		API:            "SYNO.FileStation.Sharing",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     3,
		DefaultVersion: 3,
		Path:           "entry.cgi",
		Category:       "files",
		Summary:        "List File Station shared links",
		Pagination:     &PaginationSpec{OffsetParam: "offset", LimitParam: "limit", DefaultLimit: 50, MaxLimit: 200, ResultKey: "links"},
	},
	{
		API:            "SYNO.Core.Share",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "files",
		Summary:        "List DSM shared folders and their properties",
		Pagination:     &PaginationSpec{ResultKey: "shares"},
		NeedsAdmin:     true,
	},

	// --- docker ---
	{
		API:            "SYNO.Docker.Container",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "docker",
		Summary:        "List Container Manager (Docker) containers",
		Pagination:     &PaginationSpec{OffsetParam: "offset", LimitParam: "limit", DefaultLimit: 50, MaxLimit: 200, ResultKey: "containers"},
		Params: []Param{
			{Name: "type", Type: "string", Default: "all", Description: "Container filter: \"all\" or \"running\"."},
			{Name: "offset", Type: "integer", Default: "0", Description: "Number of containers to skip."},
			{Name: "limit", Type: "integer", Default: "50", Description: "Maximum number of containers to return."},
		},
	},
	{
		API:            "SYNO.Docker.Image",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "docker",
		Summary:        "List downloaded Docker images",
		Pagination:     &PaginationSpec{OffsetParam: "offset", LimitParam: "limit", DefaultLimit: 50, MaxLimit: 200, ResultKey: "images"},
		Params: []Param{
			{Name: "offset", Type: "integer", Default: "0", Description: "Number of images to skip."},
			{Name: "limit", Type: "integer", Default: "50", Description: "Maximum number of images to return."},
		},
	},
	{
		API:            "SYNO.Docker.Network",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "docker",
		Summary:        "List Docker networks",
	},
	{
		API:            "SYNO.Docker.Project",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "docker",
		Summary:        "List Container Manager Compose projects",
	},

	// --- users ---
	{
		API:            "SYNO.Core.User",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "users",
		Summary:        "List DSM local users",
		Pagination:     &PaginationSpec{OffsetParam: "offset", LimitParam: "limit", DefaultLimit: 50, MaxLimit: 200, ResultKey: "users"},
		NeedsAdmin:     true,
		Params: []Param{
			{Name: "offset", Type: "integer", Default: "0", Description: "Number of users to skip."},
			{Name: "limit", Type: "integer", Default: "50", Description: "Maximum number of users to return."},
		},
	},
	{
		API:            "SYNO.Core.Group",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "users",
		Summary:        "List DSM local groups",
		Pagination:     &PaginationSpec{OffsetParam: "offset", LimitParam: "limit", DefaultLimit: 50, MaxLimit: 200, ResultKey: "groups"},
		NeedsAdmin:     true,
		Params: []Param{
			{Name: "offset", Type: "integer", Default: "0", Description: "Number of groups to skip."},
			{Name: "limit", Type: "integer", Default: "50", Description: "Maximum number of groups to return."},
		},
	},
	{
		API:            "SYNO.Core.CurrentConnection",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "users",
		Summary:        "List active user connections to the NAS",
		Pagination:     &PaginationSpec{OffsetParam: "offset", LimitParam: "limit", DefaultLimit: 50, MaxLimit: 200, ResultKey: "items"},
		NeedsAdmin:     true,
		Params: []Param{
			{Name: "offset", Type: "integer", Default: "0", Description: "Number of connections to skip."},
			{Name: "limit", Type: "integer", Default: "50", Description: "Maximum number of connections to return."},
		},
	},

	// --- network ---
	{
		API:            "SYNO.Core.Network",
		Method:         "get",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "network",
		Summary:        "Get general network settings, gateway, and DNS configuration",
	},
	{
		API:            "SYNO.Core.Network.Ethernet",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "network",
		Summary:        "List physical Ethernet interfaces and link state",
	},
	{
		API:            "SYNO.Core.Network.Bond",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "network",
		Summary:        "List bonded network interfaces",
	},
	{
		API:            "SYNO.Core.DDNS.Record",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "network",
		Summary:        "List configured DDNS records and update status",
	},
	{
		API:            "SYNO.Core.Service.PortInfo",
		Method:         "load",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "network",
		Summary:        "List built-in and package network port assignments",
	},

	// --- security ---
	{
		API:            "SYNO.Core.Certificate.CRT",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "security",
		Summary:        "List TLS certificates installed in DSM",
		NeedsAdmin:     true,
	},
	{
		API:            "SYNO.Core.Security.AutoBlock",
		Method:         "get",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "security",
		Summary:        "Get DSM auto-block policy settings",
	},
	{
		API:            "SYNO.Core.Security.Firewall.Profile",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "security",
		Summary:        "List firewall profile names",
	},

	// --- tasks ---
	{
		API:            "SYNO.Core.TaskScheduler",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "tasks",
		Summary:        "List DSM Task Scheduler tasks",
		Pagination:     &PaginationSpec{ResultKey: "tasks"},
		NeedsAdmin:     true,
	},

	// --- logs ---
	{
		API:            "SYNO.LogCenter.Log",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "logs",
		Summary:        "List Log Center system logs",
		Pagination:     &PaginationSpec{OffsetParam: "offset", LimitParam: "limit", DefaultLimit: 50, MaxLimit: 200, ResultKey: "items"},
		Params: []Param{
			{Name: "offset", Type: "integer", Default: "0", Description: "Number of log entries to skip."},
			{Name: "limit", Type: "integer", Default: "50", Description: "Maximum number of log entries to return."},
		},
	},
	{
		API:            "SYNO.Core.SyslogClient.Log",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "logs",
		Summary:        "List recent DSM syslog client entries and severity counts",
		Pagination:     &PaginationSpec{OffsetParam: "offset", LimitParam: "limit", DefaultLimit: 50, MaxLimit: 200, ResultKey: "items"},
		Params: []Param{
			{Name: "offset", Type: "integer", Default: "0", Description: "Number of log entries to skip."},
			{Name: "limit", Type: "integer", Default: "50", Description: "Maximum number of log entries to return."},
		},
	},
	{
		API:            "SYNO.Core.SyslogClient.Status",
		Method:         "latestlog_get",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "logs",
		Summary:        "Get the latest system log summary entries",
	},
}

var catalogIndex = buildCatalogIndex()

func buildCatalogIndex() map[string]Endpoint {
	idx := make(map[string]Endpoint, len(catalog))
	for _, ep := range catalog {
		idx[ep.API+"\x00"+ep.Method] = ep
	}
	return idx
}

// Lookup returns the catalogued endpoint for an exact (api, method) pair.
func Lookup(api, method string) (Endpoint, bool) {
	ep, ok := catalogIndex[api+"\x00"+method]
	return ep, ok
}

// ByAPI returns all catalogued endpoints matching the given API name.
func ByAPI(api string) []Endpoint {
	var out []Endpoint
	for _, ep := range catalog {
		if ep.API == api {
			out = append(out, ep)
		}
	}
	return out
}

// All returns a copy of all catalogued read-only endpoints.
func All() []Endpoint {
	out := make([]Endpoint, len(catalog))
	copy(out, catalog)
	return out
}

// Categories returns the sorted list of unique endpoint categories.
func Categories() []string {
	seen := make(map[string]struct{})
	var out []string
	for _, ep := range catalog {
		if _, ok := seen[ep.Category]; ok {
			continue
		}
		seen[ep.Category] = struct{}{}
		out = append(out, ep.Category)
	}
	slices.Sort(out)
	return out
}

// Search filters catalogued endpoints by optional category and space-separated query tokens.
func Search(query, category string) []Endpoint {
	category = strings.TrimSpace(strings.ToLower(category))
	tokens := strings.Fields(strings.ToLower(query))

	var out []Endpoint
	for _, ep := range catalog {
		if category != "" && strings.ToLower(ep.Category) != category {
			continue
		}
		if len(tokens) > 0 && !matchesTokens(ep, tokens) {
			continue
		}
		out = append(out, ep)
	}
	return out
}

func matchesTokens(ep Endpoint, tokens []string) bool {
	haystack := strings.ToLower(ep.API + " " + ep.Method + " " + ep.Category + " " + ep.Summary + " " + ep.Description)
	for _, tok := range tokens {
		if !strings.Contains(haystack, tok) {
			return false
		}
	}
	return true
}
