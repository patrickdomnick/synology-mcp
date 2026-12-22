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
	JSONQuote   bool   `json:"json_quote,omitempty"`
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

// Endpoint describes a single catalogued DSM API method.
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
	Write           bool            `json:"write,omitempty"`
	Destructive     bool            `json:"destructive,omitempty"`
	MultipartUpload bool            `json:"multipart_upload,omitempty"`
	RiskNote        string          `json:"risk_note,omitempty"`
	// WebhookConfig marks writes whose url parameter is a secret reference.
	WebhookConfig bool `json:"-"`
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
var catalog = append(photoCatalog, []Endpoint{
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
	{
		API:            "SYNO.Docker.Project",
		Method:         "get",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "docker",
		Summary:        "Get a Container Manager Compose project's compose.yaml and container status",
		NeedsAdmin:     true,
		Params: []Param{
			{Name: "id", Type: "string", Required: true, JSONQuote: true, Description: "Project UUID from SYNO.Docker.Project list."},
		},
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
	{
		API:            "SYNO.Core.AppPortal.ReverseProxy",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "network",
		Summary:        "List DSM Reverse Proxy rules",
		NeedsAdmin:     true,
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
	{
		API:            "SYNO.Core.AppPortal.AccessControl",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "security",
		Summary:        "List DSM Reverse Proxy Access Control profiles",
		NeedsAdmin:     true,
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

	// --- backup ---
	{
		API:            "SYNO.ActiveBackup.Device",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "backup",
		Summary:        "List devices registered with Active Backup for Business",
		Pagination:     &PaginationSpec{ResultKey: "devices"},
		NeedsAdmin:     true,
		Params: []Param{
			{Name: "backup_type", Type: "integer", Description: "Optional backup type filter (e.g. 2 for PC, 3 for physical server)."},
		},
	},
	{
		API:            "SYNO.ActiveBackup.Task",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "backup",
		Summary:        "List Active Backup for Business tasks and optional live status",
		Pagination:     &PaginationSpec{ResultKey: "tasks"},
		NeedsAdmin:     true,
		Params: []Param{
			{Name: "load_status", Type: "boolean", Description: "Include current task execution status."},
			{Name: "load_result", Type: "boolean", Description: "Include latest backup result summary."},
			{Name: "load_versions", Type: "boolean", Description: "Include version counts and metadata."},
			{Name: "load_verify_status", Type: "boolean", Description: "Include verification status."},
			{Name: "filter", Type: "json_object", Description: "Optional JSON filter object."},
		},
	},
	{
		API:            "SYNO.ActiveBackup.TaskTemplate",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "backup",
		Summary:        "List Active Backup for Business task templates",
		Pagination:     &PaginationSpec{ResultKey: "template_list"},
		NeedsAdmin:     true,
	},
	{
		API:            "SYNO.ActiveBackup.Log",
		Method:         "list_result",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "backup",
		Summary:        "List Active Backup for Business job results and history",
		Pagination:     &PaginationSpec{OffsetParam: "offset", LimitParam: "limit", DefaultLimit: 50, MaxLimit: 200, ResultKey: "results"},
		NeedsAdmin:     true,
		Params: []Param{
			{Name: "offset", Type: "integer", Default: "0", Description: "Number of results to skip."},
			{Name: "limit", Type: "integer", Default: "50", Description: "Maximum number of results to return."},
		},
	},
	{
		API:            "SYNO.ActiveBackup.Version",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "backup",
		Summary:        "List backup versions for an Active Backup for Business task",
		Pagination:     &PaginationSpec{ResultKey: "versions"},
		NeedsAdmin:     true,
		Params: []Param{
			{Name: "task_id", Type: "integer", Required: true, Description: "Task ID from SYNO.ActiveBackup.Task list."},
		},
	},
	{
		API:            "SYNO.ActiveBackup.Share",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "backup",
		Summary:        "List shared folders available as Active Backup destinations",
		Pagination:     &PaginationSpec{ResultKey: "shares"},
		NeedsAdmin:     true,
	},

	{
		API:            "SYNO.Backup.Task",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "backup",
		Summary:        "List Hyper Backup tasks (outgoing backups from this NAS) with last result and schedule",
		Description:    "Outgoing backups only. For backups other NAS store here, see SYNO.Backup.Service.VersionBackup.Target.",
		Pagination:     &PaginationSpec{ResultKey: "task_list"},
		NeedsAdmin:     true,
		Params: []Param{
			{Name: "additional", Type: "json_array", Default: `["last_bkp_time","next_bkp_time","last_bkp_result","schedule"]`, Description: "Extra task fields to include."},
		},
	},
	{
		API:            "SYNO.Backup.Task",
		Method:         "get",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "backup",
		Summary:        "Get one Hyper Backup task: source folders, excluded paths, destination and schedule",
		NeedsAdmin:     true,
		Params: []Param{
			{Name: "task_id", Type: "integer", Required: true, Description: "Task ID from SYNO.Backup.Task list."},
			{Name: "additional", Type: "json_array", Default: `["repository","schedule"]`, Description: "Extra task fields to include."},
		},
	},
	{
		API:            "SYNO.Backup.Task",
		Method:         "status",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "backup",
		Summary:        "Get the state of one Hyper Backup task: last run, last success, last error, next run",
		Description:    "A result of suspend or an old last_bkp_success_time means there is no current backup, even without an error state.",
		NeedsAdmin:     true,
		Params: []Param{
			{Name: "task_id", Type: "integer", Required: true, Description: "Task ID from SYNO.Backup.Task list."},
			{Name: "blOnline", Type: "boolean", Default: "false", Description: "Contact the destination as well."},
			{Name: "additional", Type: "json_array", Default: `["last_bkp_time","next_bkp_time","last_bkp_result","last_bkp_progress","last_bkp_success_version"]`, Description: "Extra status fields to include."},
		},
	},
	{
		API:            "SYNO.Backup.Target",
		Method:         "get",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "backup",
		Summary:        "Get the destination of one Hyper Backup task: reachable, encrypted, used size",
		Description:    "Contacts the destination. used_size is in KiB. Error 4455 means the destination is offline.",
		NeedsAdmin:     true,
		Params: []Param{
			{Name: "task_id", Type: "integer", Required: true, Description: "Task ID from SYNO.Backup.Task list."},
			{Name: "additional", Type: "json_array", Default: `["is_online","used_size"]`, Description: "Extra destination fields to include."},
		},
	},
	{
		API:            "SYNO.Backup.Repository",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "backup",
		Summary:        "List Hyper Backup destinations (local shares, remote NAS, cloud)",
		Pagination:     &PaginationSpec{ResultKey: "repo_list"},
		NeedsAdmin:     true,
	},
	{
		API:            "SYNO.SDS.Backup.Client.Common.Log",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "backup",
		Summary:        "List the Hyper Backup log (outgoing backups), newest first",
		Pagination:     &PaginationSpec{OffsetParam: "offset", LimitParam: "limit", DefaultLimit: 50, MaxLimit: 200, ResultKey: "log_list"},
		NeedsAdmin:     true,
		Params: []Param{
			{Name: "offset", Type: "integer", Default: "0", Description: "Number of entries to skip."},
			{Name: "limit", Type: "integer", Default: "50", Description: "Maximum number of entries to return."},
		},
	},
	{
		API:            "SYNO.Backup.Service.VersionBackup.Target",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "backup",
		Summary:        "List Hyper Backup Vault targets (backups other NAS store on this NAS) with last run and size",
		Description:    "Incoming backups. used_size is in KiB, last_backup_start_time in Unix seconds, last_backup_duration in seconds.",
		Pagination:     &PaginationSpec{ResultKey: "target_list"},
		NeedsAdmin:     true,
	},
	{
		API:            "SYNO.SDS.Backup.Server.Common.Log",
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "backup",
		Summary:        "List the Hyper Backup Vault log of one target (incoming backups), newest first",
		Description:    "Shows when the other NAS backed up and whether integrity checks passed.",
		Pagination:     &PaginationSpec{OffsetParam: "offset", LimitParam: "limit", DefaultLimit: 50, MaxLimit: 200, ResultKey: "log_list"},
		NeedsAdmin:     true,
		Params: []Param{
			{Name: "filter_target_id", Type: "integer", Required: true, Description: "Target ID from SYNO.Backup.Service.VersionBackup.Target list."},
			{Name: "offset", Type: "integer", Default: "0", Description: "Number of entries to skip."},
			{Name: "limit", Type: "integer", Default: "50", Description: "Maximum number of entries to return."},
		},
	},

	// --- write endpoints (opt-in via ALLOW_WRITES=true; only via plan_write -> apply_write) ---
	{
		API:            "SYNO.Docker.Container",
		Method:         "start",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "docker",
		Summary:        "Start a Container Manager container",
		NeedsAdmin:     true,
		Write:          true,
		Params: []Param{
			{Name: "name", Type: "string", Required: true, Description: "Exact container name."},
		},
	},
	{
		API:            "SYNO.Docker.Container",
		Method:         "stop",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "docker",
		Summary:        "Stop a running Container Manager container",
		NeedsAdmin:     true,
		Write:          true,
		Destructive:    true,
		RiskNote:       "Stopping the synology-mcp container disconnects this MCP server.",
		Params: []Param{
			{Name: "name", Type: "string", Required: true, Description: "Exact container name."},
		},
	},
	{
		API:            "SYNO.Docker.Container",
		Method:         "restart",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "docker",
		Summary:        "Restart a Container Manager container",
		NeedsAdmin:     true,
		Write:          true,
		RiskNote:       "Restarting a container temporarily interrupts its service.",
		Params: []Param{
			{Name: "name", Type: "string", Required: true, Description: "Exact container name."},
		},
	},
	{
		API:            "SYNO.Docker.Project",
		Method:         "start",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "docker",
		Summary:        "Start a Container Manager Compose project",
		NeedsAdmin:     true,
		Write:          true,
		Params: []Param{
			{Name: "id", Type: "string", Required: true, JSONQuote: true, Description: "Project UUID from SYNO.Docker.Project list."},
		},
	},
	{
		API:            "SYNO.Docker.Project",
		Method:         "stop",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "docker",
		Summary:        "Stop a Container Manager Compose project",
		NeedsAdmin:     true,
		Write:          true,
		Destructive:    true,
		RiskNote:       "Stopping the synology-mcp project stops this MCP server.",
		Params: []Param{
			{Name: "id", Type: "string", Required: true, JSONQuote: true, Description: "Project UUID from SYNO.Docker.Project list."},
		},
	},
	{
		API:            "SYNO.Docker.Project",
		Method:         "restart",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "docker",
		Summary:        "Restart a Container Manager Compose project",
		NeedsAdmin:     true,
		Write:          true,
		RiskNote:       "Restarting a project temporarily interrupts its containers.",
		Params: []Param{
			{Name: "id", Type: "string", Required: true, JSONQuote: true, Description: "Project UUID from SYNO.Docker.Project list."},
		},
	},
	{
		API:            "SYNO.Docker.Project",
		Method:         "build",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "docker",
		Summary:        "Build or recreate a Container Manager Compose project",
		NeedsAdmin:     true,
		Write:          true,
		RiskNote:       "Rebuilds and recreates containers defined by the project's compose.yaml.",
		Params: []Param{
			{Name: "id", Type: "string", Required: true, JSONQuote: true, Description: "Project UUID from SYNO.Docker.Project list."},
		},
	},
	{
		API:            "SYNO.Docker.Project",
		Method:         "create",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "docker",
		Summary:        "Create a new Container Manager Compose project",
		NeedsAdmin:     true,
		Write:          true,
		Params: []Param{
			{Name: "name", Type: "string", Required: true, Description: "Project name."},
			{Name: "share_path", Type: "string", Required: true, Description: "Shared folder project path (e.g. \"/docker/my-app\")."},
			{Name: "content", Type: "string", Required: true, Description: "Full compose.yaml contents."},
		},
	},
	{
		API:            "SYNO.Docker.Project",
		Method:         "update",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "docker",
		Summary:        "Update a Container Manager Compose project's compose.yaml",
		NeedsAdmin:     true,
		Write:          true,
		RiskNote:       "Overwrites the project's compose.yaml; run SYNO.Docker.Project build or restart afterward to apply changes.",
		Params: []Param{
			{Name: "id", Type: "string", Required: true, JSONQuote: true, Description: "Project UUID from SYNO.Docker.Project list."},
			{Name: "content", Type: "string", Required: true, Description: "Updated compose.yaml contents."},
		},
	},
	{
		API:            "SYNO.Core.Package.Control",
		Method:         "start",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "packages",
		Summary:        "Start an installed DSM package",
		NeedsAdmin:     true,
		Write:          true,
		Params: []Param{
			{Name: "id", Type: "string", Required: true, Description: "Package ID (for example \"ContainerManager\")."},
		},
	},
	{
		API:            "SYNO.Core.Package.Control",
		Method:         "stop",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "packages",
		Summary:        "Stop a running DSM package",
		NeedsAdmin:     true,
		Write:          true,
		Destructive:    true,
		RiskNote:       "Stopping ContainerManager also stops this MCP server container.",
		Params: []Param{
			{Name: "id", Type: "string", Required: true, Description: "Package ID."},
		},
	},
	{
		API:            "SYNO.Core.TaskScheduler",
		Method:         "run",
		MinVersion:     1,
		MaxVersion:     4,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "tasks",
		Summary:        "Run one or more DSM Task Scheduler tasks immediately",
		NeedsAdmin:     true,
		Write:          true,
		RiskNote:       "Executes the configured task script or action immediately on the NAS.",
		Params: []Param{
			{Name: "tasks", Type: "json_array", Required: true, Description: "JSON array of task IDs, e.g. [1]."},
		},
	},
	{
		API:            "SYNO.Core.TaskScheduler",
		Method:         "set_enable",
		MinVersion:     1,
		MaxVersion:     4,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "tasks",
		Summary:        "Enable or disable DSM Task Scheduler tasks",
		NeedsAdmin:     true,
		Write:          true,
		Params: []Param{
			{Name: "status", Type: "json_array", Required: true, Description: "JSON array of {\"id\": <int>, \"enable\": <bool>} objects."},
		},
	},
	{
		API:            "SYNO.FileStation.CreateFolder",
		Method:         "create",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "files",
		Summary:        "Create a folder inside a File Station shared folder",
		Write:          true,
		Params: []Param{
			{Name: "folder_path", Type: "json_array", Required: true, Description: "Parent folder path(s) as JSON array, e.g. [\"/docker\"]."},
			{Name: "name", Type: "json_array", Required: true, Description: "New folder name(s) as JSON array, e.g. [\"new-dir\"]."},
			{Name: "force_parent", Type: "boolean", Default: "false", Description: "Create missing parent folders if true."},
		},
	},
	{
		API:            "SYNO.FileStation.Rename",
		Method:         "rename",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "files",
		Summary:        "Rename a file or folder in File Station",
		Write:          true,
		Destructive:    true,
		RiskNote:       "Renaming active files or folders can break running services or shares.",
		Params: []Param{
			{Name: "path", Type: "json_array", Required: true, Description: "Target path(s) as JSON array."},
			{Name: "name", Type: "json_array", Required: true, Description: "New name(s) as JSON array."},
		},
	},
	{
		API:            "SYNO.Core.AppPortal.ReverseProxy",
		Method:         "create",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "network",
		Summary:        "Create a DSM Reverse Proxy rule",
		NeedsAdmin:     true,
		Write:          true,
		RiskNote:       "Attaching an Access Control profile is recommended for any exposed endpoint.",
		Params: []Param{
			{Name: "entry", Type: "json_object", Required: true, Description: "Reverse proxy rule JSON object (description, frontend, backend)."},
		},
	},
	{
		API:            "SYNO.Core.AppPortal.ReverseProxy",
		Method:         "update",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "network",
		Summary:        "Update an existing DSM Reverse Proxy rule",
		NeedsAdmin:     true,
		Write:          true,
		Destructive:    true,
		RiskNote:       "Modifying the synology-mcp reverse proxy rule can cut off access to this server.",
		Params: []Param{
			{Name: "entry", Type: "json_object", Required: true, Description: "Full reverse proxy rule JSON object including UUID."},
		},
	},
	{
		API:            "SYNO.Core.AppPortal.ReverseProxy",
		Method:         "delete",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "network",
		Summary:        "Delete one or more DSM Reverse Proxy rules",
		NeedsAdmin:     true,
		Write:          true,
		Destructive:    true,
		RiskNote:       "Deleting a reverse proxy rule immediately stops forwarding traffic for that endpoint.",
		Params: []Param{
			{Name: "UUID", Type: "json_array", Required: true, Description: "JSON array of reverse proxy rule UUIDs."},
		},
	},
	{
		API:            "SYNO.Core.AppPortal.AccessControl",
		Method:         "create",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "security",
		Summary:        "Create a DSM Reverse Proxy Access Control profile",
		NeedsAdmin:     true,
		Write:          true,
		Params: []Param{
			{Name: "entry", Type: "json_object", Required: true, Description: "Access control profile JSON object (name, rules)."},
		},
	},
	{
		API:            "SYNO.Core.AppPortal.AccessControl",
		Method:         "update",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "security",
		Summary:        "Update an existing DSM Reverse Proxy Access Control profile",
		NeedsAdmin:     true,
		Write:          true,
		Destructive:    true,
		RiskNote:       "Removing your client IP from the active profile will immediately lock out MCP access.",
		Params: []Param{
			{Name: "entry", Type: "json_object", Required: true, Description: "Access control profile JSON object including UUID."},
		},
	},
	{
		API:            "SYNO.Core.AppPortal.AccessControl",
		Method:         "delete",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "security",
		Summary:        "Delete DSM Reverse Proxy Access Control profiles",
		NeedsAdmin:     true,
		Write:          true,
		Destructive:    true,
		RiskNote:       "Deleting an Access Control profile removes IP restrictions on any rule using it.",
		Params: []Param{
			{Name: "UUID", Type: "json_array", Required: true, Description: "JSON array of Access Control profile UUIDs."},
		},
	},
	{
		API:            "SYNO.Core.DDNS.Record",
		Method:         "update_now",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "network",
		Summary:        "Trigger an immediate DDNS record update",
		NeedsAdmin:     true,
		Write:          true,
		Params: []Param{
			{Name: "id", Type: "string", Required: true, Description: "DDNS record ID from SYNO.Core.DDNS.Record list."},
		},
	},
	{
		API:            "SYNO.Core.Hardware.BeepControl",
		Method:         "stop",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "system",
		Summary:        "Silence the NAS hardware buzzer beep",
		NeedsAdmin:     true,
		Write:          true,
	},
	{
		API:             "SYNO.FileStation.Upload",
		Method:          "upload",
		MinVersion:      2,
		MaxVersion:      2,
		DefaultVersion:  2,
		Path:            "entry.cgi",
		Category:        "files",
		Summary:         "Upload or overwrite a text/config file in a File Station shared folder",
		Write:           true,
		Destructive:     true,
		MultipartUpload: true,
		RiskNote:        "When overwrite=true (default), replaces any existing file at the destination path.",
		Params: []Param{
			{Name: "path", Type: "string", Required: true, Description: "Destination shared folder path starting with \"/\" (e.g. \"/docker/my-app\")."},
			{Name: "filename", Type: "string", Required: true, Description: "Destination file name without directory separators (e.g. \".env\" or \"compose.yaml\")."},
			{Name: "content", Type: "string", Required: true, Description: "UTF-8 file content to upload (max 256 KiB)."},
			{Name: "overwrite", Type: "boolean", Default: "true", Description: "Overwrite destination file if it already exists (default true)."},
			{Name: "create_parents", Type: "boolean", Default: "false", Description: "Create missing parent folders if true (default false)."},
		},
	},
	{
		API:            "SYNO.ActiveBackup.Task",
		Method:         "backup",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "backup",
		Summary:        "Trigger an immediate Active Backup for Business run for one or more tasks",
		NeedsAdmin:     true,
		Write:          true,
		RiskNote:       "Starts an immediate backup run on the target device(s), consuming network and disk I/O.",
		Params: []Param{
			{Name: "task_ids", Type: "json_array", Required: true, Description: "JSON array of task IDs, e.g. [1]."},
		},
	},
	{
		API:            "SYNO.ActiveBackup.Task",
		Method:         "cancel",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "backup",
		Summary:        "Cancel one or more running Active Backup for Business tasks",
		NeedsAdmin:     true,
		Write:          true,
		Destructive:    true,
		RiskNote:       "Cancels in-progress backup job(s); partial runs will not produce a complete restore point.",
		Params: []Param{
			{Name: "task_ids", Type: "json_array", Required: true, Description: "JSON array of task IDs, e.g. [1]."},
		},
	},
	{
		API:            "SYNO.ActiveBackup.Task",
		Method:         "set",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "backup",
		Summary:        "Update configuration of an existing Active Backup for Business task",
		NeedsAdmin:     true,
		Write:          true,
		RiskNote:       "Modifies backup schedule, retention, or transfer settings for the specified task.",
		Params: []Param{
			{Name: "task_id", Type: "integer", Required: true, Description: "Task ID from SYNO.ActiveBackup.Task list."},
			{Name: "task_name", Type: "string", JSONQuote: true, Description: "Optional updated task name."},
			{Name: "sched_content", Type: "json_object", Description: "Schedule configuration JSON object."},
			{Name: "retention_policy", Type: "json_object", Description: "Retention policy JSON object."},
			{Name: "enable_compress_transfer", Type: "boolean", Description: "Enable transfer compression."},
			{Name: "enable_encrypt_transfer", Type: "boolean", Description: "Enable transfer encryption."},
			{Name: "enable_notify", Type: "boolean", Description: "Enable task notifications."},
		},
	},
	{
		API:            "SYNO.ActiveBackup.TaskTemplate",
		Method:         "create",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "backup",
		Summary:        "Create an Active Backup for Business task template",
		NeedsAdmin:     true,
		Write:          true,
		Params: []Param{
			{Name: "template_name", Type: "string", Required: true, JSONQuote: true, Description: "Template name."},
			{Name: "backup_type", Type: "integer", Required: true, Description: "Backup type ID (e.g. 2 for PC)."},
			{Name: "platform_type", Type: "integer", Required: true, Description: "Platform type ID (e.g. 1 for Windows)."},
			{Name: "share_name", Type: "string", Required: true, JSONQuote: true, Description: "Destination shared folder name (e.g. \"ActiveBackupforBusiness\")."},
			{Name: "sched_content", Type: "json_object", Description: "Schedule configuration JSON object."},
			{Name: "retention_policy", Type: "json_object", Description: "Retention policy JSON object."},
		},
	},
	{
		API:            "SYNO.ActiveBackup.TaskTemplate",
		Method:         "set",
		MinVersion:     1,
		MaxVersion:     2,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "backup",
		Summary:        "Update an existing Active Backup for Business task template",
		NeedsAdmin:     true,
		Write:          true,
		RiskNote:       "Updates template defaults applied to matching newly registered devices.",
		Params: []Param{
			{Name: "template_id", Type: "integer", Required: true, Description: "Template ID from SYNO.ActiveBackup.TaskTemplate list."},
			{Name: "template_name", Type: "string", JSONQuote: true, Description: "Optional updated template name."},
			{Name: "sched_content", Type: "json_object", Description: "Schedule configuration JSON object."},
			{Name: "retention_policy", Type: "json_object", Description: "Retention policy JSON object."},
		},
	},
	{
		API:            webhookAPI,
		Method:         "list",
		MinVersion:     2,
		MaxVersion:     2,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "notifications",
		Summary:        "List notification webhooks with their rule",
		Description:    "Webhook URLs, header values and body text are hidden. Undocumented by Synology: names and values follow DSM 7.4's own web interface.",
		NeedsAdmin:     true,
	},
	{
		API:            ruleTemplateAPI,
		Method:         "list",
		MinVersion:     1,
		MaxVersion:     1,
		DefaultVersion: 1,
		Path:           "entry.cgi",
		Category:       "notifications",
		Summary:        "List notification rules (All, Warning, Critical, custom) and what uses them",
		Description:    "Gives the template_id that a webhook needs. Undocumented by Synology: names and values follow DSM 7.4's own web interface.",
		NeedsAdmin:     true,
	},
	{
		API:            webhookAPI,
		Method:         "create",
		MinVersion:     2,
		MaxVersion:     2,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "notifications",
		Summary:        "Create a custom notification webhook (HTTP POST)",
		Description:    "Undocumented by Synology: names and values follow DSM 7.4's own web interface.",
		NeedsAdmin:     true,
		Write:          true,
		WebhookConfig:  true,
		RiskNote:       "DSM starts sending event details to the referenced URL. Parameters come from DSM's own web interface, not from Synology documentation; check the list method afterwards.",
		Params: []Param{
			{Name: "provider", Type: "string", Required: true, Description: "Name shown in DSM; must not repeat an existing webhook's name."},
			{Name: "template_id", Type: "integer", Required: true, Description: "Rule deciding which events are sent: template_id from " + ruleTemplateAPI + " list. Match config.default_type (All, Warning, Critical); IDs can differ between systems."},
			{Name: "url", Type: "secret_reference", Required: true, Description: "Reference to a webhook_* file in the server's secrets folder, e.g. \"secret:webhook_discord\". Never send the URL itself. It is read when the plan is applied and must be https; DSM's port and needssl follow from it."},
			{Name: "req_param", Type: "string", Required: true, Description: "Request body template. Must contain @@TEXT@@, e.g. {\"content\": \"@@TEXT@@\"} for Discord."},
			{Name: "req_header", Type: "string", Description: "Request headers, one Name:value per line, including Content-Type. Default Content-Type:application/json. Do not put tokens here."},
			{Name: "prefix", Type: "string", Description: "Subject prefix. Default empty."},
			{Name: "use_default_lang", Type: "boolean", Default: "false", Description: "Send in English; DSM then wants a plain ASCII prefix."},
			{Name: "interval", Type: "integer", Default: "0", Description: "Minutes to wait between messages, 1-10000; 0 sends at once. DSM's form treats it as optional."},
		},
	},
	{
		API:            webhookAPI,
		Method:         "set",
		MinVersion:     2,
		MaxVersion:     2,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "notifications",
		Summary:        "Replace the settings of a custom notification webhook",
		Description:    "Send all parameters, not only the changed ones. Undocumented by Synology: names and values follow DSM 7.4's own web interface.",
		NeedsAdmin:     true,
		Write:          true,
		WebhookConfig:  true,
		RiskNote:       "Replaces every setting of the webhook, including its URL, and turns it into a custom webhook. Do not use it on Synology Chat, Teams, LINE or SMS webhooks.",
		Params: []Param{
			{Name: "profile_id", Type: "integer", Required: true, Description: "Webhook profile_id from the list method."},
			{Name: "provider", Type: "string", Required: true, Description: "Name shown in DSM; must not repeat an existing webhook's name."},
			{Name: "template_id", Type: "integer", Required: true, Description: "Rule deciding which events are sent: template_id from " + ruleTemplateAPI + " list. Match config.default_type (All, Warning, Critical); IDs can differ between systems."},
			{Name: "url", Type: "secret_reference", Required: true, Description: "Reference to a webhook_* file in the server's secrets folder, e.g. \"secret:webhook_discord\". Never send the URL itself. It is read when the plan is applied and must be https; DSM's port and needssl follow from it."},
			{Name: "req_param", Type: "string", Required: true, Description: "Request body template. Must contain @@TEXT@@, e.g. {\"content\": \"@@TEXT@@\"} for Discord."},
			{Name: "req_header", Type: "string", Description: "Request headers, one Name:value per line, including Content-Type. Default Content-Type:application/json. Do not put tokens here."},
			{Name: "prefix", Type: "string", Description: "Subject prefix. Default empty."},
			{Name: "use_default_lang", Type: "boolean", Default: "false", Description: "Send in English; DSM then wants a plain ASCII prefix."},
			{Name: "interval", Type: "integer", Default: "0", Description: "Minutes to wait between messages, 1-10000; 0 sends at once. DSM's form treats it as optional."},
		},
	},
	{
		API:            webhookAPI,
		Method:         "delete",
		MinVersion:     2,
		MaxVersion:     2,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "notifications",
		Summary:        "Delete a notification webhook",
		Description:    "Undocumented by Synology: names and values follow DSM 7.4's own web interface.",
		NeedsAdmin:     true,
		Write:          true,
		Destructive:    true,
		RiskNote:       "Permanently removes the webhook; alerts are no longer sent to it.",
		Params: []Param{
			{Name: "profile_id", Type: "integer", Required: true, Description: "Webhook profile_id from the list method."},
		},
	},
	{
		API:            webhookAPI,
		Method:         "send_test",
		MinVersion:     2,
		MaxVersion:     2,
		DefaultVersion: 2,
		Path:           "entry.cgi",
		Category:       "notifications",
		Summary:        "Send a test message through a notification webhook",
		Description:    "Undocumented by Synology: names and values follow DSM 7.4's own web interface.",
		NeedsAdmin:     true,
		Write:          true,
		RiskNote:       "Posts a real test message to the webhook's channel.",
		Params: []Param{
			{Name: "profile_id", Type: "integer", Required: true, Description: "Webhook profile_id from the list method."},
		},
	},
}...)

var catalogIndex = buildCatalogIndex()

func buildCatalogIndex() map[string]Endpoint {
	idx := make(map[string]Endpoint, len(catalog))
	for _, ep := range catalog {
		idx[ep.API+"\x00"+ep.Method] = ep
	}
	return idx
}

// Lookup returns the catalogued endpoint (read or write) for an exact (api, method) pair.
func Lookup(api, method string) (Endpoint, bool) {
	ep, ok := catalogIndex[api+"\x00"+method]
	return ep, ok
}

// LookupRead returns the catalogued read-only endpoint for an exact (api, method) pair.
func LookupRead(api, method string) (Endpoint, bool) {
	ep, ok := catalogIndex[api+"\x00"+method]
	if !ok || ep.Write {
		return Endpoint{}, false
	}
	return ep, true
}

// LookupWrite returns the catalogued write endpoint for an exact (api, method) pair.
func LookupWrite(api, method string) (Endpoint, bool) {
	ep, ok := catalogIndex[api+"\x00"+method]
	if !ok || !ep.Write {
		return Endpoint{}, false
	}
	return ep, true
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

// All returns a copy of all catalogued endpoints (read and write).
func All() []Endpoint {
	out := make([]Endpoint, len(catalog))
	copy(out, catalog)
	return out
}

// AllRead returns a copy of all catalogued read-only endpoints.
func AllRead() []Endpoint {
	var out []Endpoint
	for _, ep := range catalog {
		if !ep.Write {
			out = append(out, ep)
		}
	}
	return out
}

// AllWrite returns a copy of all catalogued write endpoints.
func AllWrite() []Endpoint {
	var out []Endpoint
	for _, ep := range catalog {
		if ep.Write {
			out = append(out, ep)
		}
	}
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
	return SearchAccess(query, category, "all")
}

// SearchAccess filters catalogued endpoints by category, query tokens, and access ("all", "read", or "write").
func SearchAccess(query, category, access string) []Endpoint {
	category = strings.TrimSpace(strings.ToLower(category))
	access = strings.TrimSpace(strings.ToLower(access))
	tokens := strings.Fields(strings.ToLower(query))

	var out []Endpoint
	for _, ep := range catalog {
		switch access {
		case "read":
			if ep.Write {
				continue
			}
		case "write":
			if !ep.Write {
				continue
			}
		}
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
