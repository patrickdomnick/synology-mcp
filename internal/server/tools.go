package server

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/patrickdomnick/synology-mcp/internal/config"
	"github.com/patrickdomnick/synology-mcp/internal/dsm"
)

func registerTools(s *mcp.Server, cfg *config.Config, client *dsm.Client, version string) {
	closedWorld := false
	openWorld := true
	notDestructive := false
	destructive := true
	notIdempotent := false

	readOnlyClosed := &mcp.ToolAnnotations{
		ReadOnlyHint:    true,
		DestructiveHint: &notDestructive,
		IdempotentHint:  true,
		OpenWorldHint:   &closedWorld,
	}
	readOnlyNAS := &mcp.ToolAnnotations{
		ReadOnlyHint:    true,
		DestructiveHint: &notDestructive,
		IdempotentHint:  true,
		OpenWorldHint:   &openWorld,
	}
	planOnlyClosed := &mcp.ToolAnnotations{
		ReadOnlyHint:    true,
		DestructiveHint: &notDestructive,
		IdempotentHint:  notIdempotent,
		OpenWorldHint:   &closedWorld,
	}
	writeNAS := &mcp.ToolAnnotations{
		ReadOnlyHint:    false,
		DestructiveHint: &destructive,
		IdempotentHint:  notIdempotent,
		OpenWorldHint:   &openWorld,
	}

	mcp.AddTool(s, &mcp.Tool{
		Name:        "server_status",
		Description: "Report this MCP server's version, read/write mode, catalogue size, and whether its Synology connection is configured. Does not contact Synology.",
		Annotations: readOnlyClosed,
	}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, statusOutput, error) {
		mode := "read-only"
		if cfg.AllowWrites {
			mode = "read-write"
		}
		return nil, statusOutput{
			Version:            version,
			Mode:               mode,
			WritesEnabled:      cfg.AllowWrites,
			UpstreamConfigured: len(cfg.Missing) == 0 && client != nil,
			Missing:            append([]string{}, cfg.Missing...),
			CatalogEndpoints:   len(dsm.AllRead()),
			WriteEndpoints:     len(dsm.AllWrite()),
		}, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "search_endpoints",
		Description: "Search the DSM endpoint catalogue by keyword, category, or access type (read/write), optionally including uncatalogued APIs installed on the NAS.",
		Annotations: readOnlyNAS,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in searchEndpointsInput) (*mcp.CallToolResult, searchEndpointsOutput, error) {
		return handleSearchEndpoints(ctx, cfg, client, in)
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "describe_endpoint",
		Description: "Describe a DSM API or specific (api, method) endpoint, including parameters, pagination, permissions, risk notes, and whether it is callable.",
		Annotations: readOnlyNAS,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in describeEndpointInput) (*mcp.CallToolResult, describeEndpointOutput, error) {
		return handleDescribeEndpoint(ctx, cfg, client, in)
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "call_endpoint",
		Description: "Call an allowlisted read-only DSM endpoint with optional parameters, paging, and response size limiting.",
		Annotations: readOnlyNAS,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in callEndpointInput) (*mcp.CallToolResult, callEndpointOutput, error) {
		return handleCallEndpoint(ctx, client, cfg, in)
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "nas_overview",
		Description: "Get a concise overview of the NAS hardware, DSM version, uptime, temperature, CPU/memory utilization, and health status. CPU load averages are real Linux load averages (DSM's ×100 scaling is removed); compare them with cores or use load_per_core_1m.",
		Annotations: readOnlyNAS,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, nasOverviewOutput, error) {
		return handleNASOverview(ctx, client, cfg)
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "storage_summary",
		Description: "Summarize Synology storage pools, volumes, capacity usage, and physical disk SMART/temperature status.",
		Annotations: readOnlyNAS,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, storageSummaryOutput, error) {
		return handleStorageSummary(ctx, client, cfg)
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "list_packages",
		Description: "List installed DSM packages with optional status and name/description filters.",
		Annotations: readOnlyNAS,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listFilteredInput) (*mcp.CallToolResult, listPackagesOutput, error) {
		return handleListPackages(ctx, client, cfg, in)
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "list_containers",
		Description: "List Synology Container Manager (Docker) containers and Compose projects.",
		Annotations: readOnlyNAS,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listFilteredInput) (*mcp.CallToolResult, listContainersOutput, error) {
		return handleListContainers(ctx, client, cfg, in)
	})

	registerPhotoTools(s, cfg, client, readOnlyNAS)
	library := libraryOf(client)
	registerPhotoOverview(s, cfg, client, library, readOnlyNAS)

	if cfg.AllowWrites {
		mcp.AddTool(s, &mcp.Tool{
			Name:        "plan_write",
			Description: "Stage an allowlisted DSM write operation without executing it. Returns a single-use plan_id, parameter preview, and risk note for user approval before calling apply_write.",
			Annotations: planOnlyClosed,
		}, func(ctx context.Context, _ *mcp.CallToolRequest, in planWriteInput) (*mcp.CallToolResult, planWriteOutput, error) {
			return handlePlanWrite(ctx, client, cfg, in)
		})

		mcp.AddTool(s, &mcp.Tool{
			Name:        "apply_write",
			Description: "Execute a previously staged write plan by plan_id after explicit user approval. Plans expire after 5 minutes and are single-use.",
			Annotations: writeNAS,
		}, func(ctx context.Context, _ *mcp.CallToolRequest, in applyWriteInput) (*mcp.CallToolResult, applyWriteOutput, error) {
			return handleApplyWrite(ctx, client, cfg, in)
		})

		registerPhotoPlans(s, cfg, client, library, readOnlyNAS)
		registerFileMoves(s, cfg, client, readOnlyNAS)
	}
}

func requireClient(client *dsm.Client, cfg *config.Config) error {
	if client != nil {
		return nil
	}
	if len(cfg.Missing) > 0 {
		return fmt.Errorf("Synology connection is not configured; missing: %s", strings.Join(cfg.Missing, ", "))
	}
	return errors.New("Synology connection is not configured")
}

// --- search_endpoints ---

type searchEndpointsInput struct {
	Query               string `json:"query,omitempty" jsonschema:"Space-separated keywords to match against API name, method, or summary"`
	Category            string `json:"category,omitempty" jsonschema:"Optional category filter (e.g. dsm, system, storage, packages, files, docker, users, network, security, tasks, logs, notifications)"`
	Access              string `json:"access,omitempty" jsonschema:"Optional access filter: all (default), read, or write"`
	IncludeUncatalogued bool   `json:"include_uncatalogued,omitempty" jsonschema:"If true and the NAS is connected, also list matching uncatalogued APIs reported by SYNO.API.Info"`
}

type endpointSummary struct {
	API            string `json:"api"`
	Method         string `json:"method,omitempty"`
	Category       string `json:"category,omitempty"`
	Summary        string `json:"summary,omitempty"`
	DefaultVersion int    `json:"default_version,omitempty"`
	NeedsAdmin     bool   `json:"needs_admin,omitempty"`
	Write          bool   `json:"write,omitempty"`
	Destructive    bool   `json:"destructive,omitempty"`
	RiskNote       string `json:"risk_note,omitempty"`
	Callable       bool   `json:"callable"`
	AvailableOnNAS *bool  `json:"available_on_nas,omitempty"`
	NASMinVersion  int    `json:"nas_min_version,omitempty"`
	NASMaxVersion  int    `json:"nas_max_version,omitempty"`
}

type searchEndpointsOutput struct {
	TotalCatalogued int               `json:"total_catalogued"`
	Returned        int               `json:"returned"`
	Discovered      bool              `json:"discovered"`
	Categories      []string          `json:"categories"`
	Endpoints       []endpointSummary `json:"endpoints"`
	Uncatalogued    []endpointSummary `json:"uncatalogued,omitempty"`
}

func handleSearchEndpoints(ctx context.Context, cfg *config.Config, client *dsm.Client, in searchEndpointsInput) (*mcp.CallToolResult, searchEndpointsOutput, error) {
	matches := dsm.SearchAccess(in.Query, in.Category, in.Access)

	var disc map[string]dsm.DiscoveredAPI
	if client != nil {
		if d, err := client.Discover(ctx); err == nil {
			disc = d
		}
	}

	cataloguedAPIs := make(map[string]struct{})
	out := make([]endpointSummary, 0, len(matches))
	for _, ep := range matches {
		cataloguedAPIs[ep.API] = struct{}{}
		item := endpointSummary{
			API:            ep.API,
			Method:         ep.Method,
			Category:       ep.Category,
			Summary:        ep.Summary,
			DefaultVersion: ep.DefaultVersion,
			NeedsAdmin:     ep.NeedsAdmin,
			Write:          ep.Write,
			Destructive:    ep.Destructive,
			RiskNote:       ep.RiskNote,
			Callable:       !ep.Write || cfg.AllowWrites,
		}
		if disc != nil {
			d, ok := disc[ep.API]
			item.AvailableOnNAS = &ok
			if ok {
				item.NASMinVersion = d.MinVersion
				item.NASMaxVersion = d.MaxVersion
			}
		}
		out = append(out, item)
	}

	var uncatalogued []endpointSummary
	if in.IncludeUncatalogued && disc != nil {
		tokens := strings.Fields(strings.ToLower(in.Query))
		names := make([]string, 0, len(disc))
		for name := range disc {
			if _, ok := cataloguedAPIs[name]; ok {
				continue
			}
			if len(dsm.ByAPI(name)) > 0 {
				continue
			}
			if matchesAPITokens(name, tokens) {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		const maxUncatalogued = 100
		if len(names) > maxUncatalogued {
			names = names[:maxUncatalogued]
		}
		for _, name := range names {
			d := disc[name]
			avail := true
			uncatalogued = append(uncatalogued, endpointSummary{
				API:            name,
				Callable:       false,
				AvailableOnNAS: &avail,
				NASMinVersion:  d.MinVersion,
				NASMaxVersion:  d.MaxVersion,
				Summary:        "Installed on NAS but not in the allowlist",
			})
		}
	}

	return nil, searchEndpointsOutput{
		TotalCatalogued: len(dsm.All()),
		Returned:        len(out),
		Discovered:      disc != nil,
		Categories:      dsm.Categories(),
		Endpoints:       out,
		Uncatalogued:    uncatalogued,
	}, nil
}

func matchesAPITokens(name string, tokens []string) bool {
	lower := strings.ToLower(name)
	for _, tok := range tokens {
		if !strings.Contains(lower, tok) {
			return false
		}
	}
	return true
}

// --- describe_endpoint ---

type describeEndpointInput struct {
	API    string `json:"api" jsonschema:"Full DSM API name (e.g. SYNO.Core.System)"`
	Method string `json:"method,omitempty" jsonschema:"Optional method name; if omitted, lists all catalogued methods for the API"`
}

type describeEndpointOutput struct {
	API        string             `json:"api"`
	Callable   bool               `json:"callable"`
	Endpoints  []dsm.Endpoint     `json:"endpoints,omitempty"`
	Discovered *dsm.DiscoveredAPI `json:"discovered,omitempty"`
	Note       string             `json:"note,omitempty"`
}

func handleDescribeEndpoint(ctx context.Context, cfg *config.Config, client *dsm.Client, in describeEndpointInput) (*mcp.CallToolResult, describeEndpointOutput, error) {
	api := strings.TrimSpace(in.API)
	method := strings.TrimSpace(in.Method)
	if api == "" {
		return nil, describeEndpointOutput{}, errors.New("api is required")
	}

	var eps []dsm.Endpoint
	if method != "" {
		if ep, ok := dsm.Lookup(api, method); ok {
			eps = []dsm.Endpoint{ep}
		}
	} else {
		eps = dsm.ByAPI(api)
	}

	var discInfo *dsm.DiscoveredAPI
	if client != nil {
		if disc, err := client.Discover(ctx); err == nil {
			if d, ok := disc[api]; ok {
				discInfo = &d
			}
		}
	}

	callable := false
	hasWriteOnly := false
	for _, ep := range eps {
		if !ep.Write || cfg.AllowWrites {
			callable = true
		} else {
			hasWriteOnly = true
		}
	}

	out := describeEndpointOutput{
		API:        api,
		Callable:   callable,
		Endpoints:  eps,
		Discovered: discInfo,
	}
	if len(eps) == 0 {
		if discInfo != nil {
			out.Note = "API exists on the NAS, but this (api, method) is not in the allowlist and cannot be called."
		} else {
			out.Note = "Endpoint not found in the catalogue."
		}
	} else if !callable && hasWriteOnly {
		out.Note = "Write endpoint is disabled because ALLOW_WRITES is false."
	}
	return nil, out, nil
}

// --- call_endpoint ---

type callEndpointInput struct {
	API      string         `json:"api" jsonschema:"Catalogued DSM API name"`
	Method   string         `json:"method" jsonschema:"Catalogued read-only method name"`
	Version  int            `json:"version,omitempty" jsonschema:"Optional API version; defaults to the catalogue default"`
	Params   map[string]any `json:"params,omitempty" jsonschema:"Optional DSM endpoint parameters"`
	Offset   *int           `json:"offset,omitempty" jsonschema:"Optional paging offset convenience parameter for list endpoints"`
	Limit    *int           `json:"limit,omitempty" jsonschema:"Optional paging limit convenience parameter for list endpoints"`
	MaxBytes int            `json:"max_bytes,omitempty" jsonschema:"Maximum JSON response size in bytes (default 65536, max 262144)"`
}

type callEndpointOutput struct {
	API           string `json:"api"`
	Version       int    `json:"version"`
	Method        string `json:"method"`
	Data          any    `json:"data"`
	Truncated     bool   `json:"truncated"`
	TotalItems    int    `json:"total_items,omitempty"`
	ReturnedItems int    `json:"returned_items,omitempty"`
	Hint          string `json:"hint,omitempty"`
}

func handleCallEndpoint(ctx context.Context, client *dsm.Client, cfg *config.Config, in callEndpointInput) (*mcp.CallToolResult, callEndpointOutput, error) {
	if err := requireClient(client, cfg); err != nil {
		return nil, callEndpointOutput{}, err
	}
	api := strings.TrimSpace(in.API)
	method := strings.TrimSpace(in.Method)
	if api == "" || method == "" {
		return nil, callEndpointOutput{}, errors.New("api and method are required")
	}

	params := make(map[string]any, len(in.Params)+2)
	maps.Copy(params, in.Params)

	if ep, ok := dsm.LookupRead(api, method); ok && ep.Pagination != nil {
		if in.Offset != nil && ep.Pagination.OffsetParam != "" {
			if _, exists := params[ep.Pagination.OffsetParam]; !exists {
				params[ep.Pagination.OffsetParam] = max(0, *in.Offset)
			}
		}
		if in.Limit != nil && ep.Pagination.LimitParam != "" {
			if _, exists := params[ep.Pagination.LimitParam]; !exists {
				lim := max(1, *in.Limit)
				if ep.Pagination.MaxLimit > 0 {
					lim = min(lim, ep.Pagination.MaxLimit)
				}
				params[ep.Pagination.LimitParam] = lim
			}
		}
	}

	res, err := client.Call(ctx, api, in.Version, method, params)
	if err != nil {
		return nil, callEndpointOutput{}, err
	}
	limited := dsm.LimitSize(res.Data, in.MaxBytes)
	return nil, callEndpointOutput{
		API:           res.API,
		Version:       res.Version,
		Method:        res.Method,
		Data:          limited.Data,
		Truncated:     limited.Truncated,
		TotalItems:    limited.TotalItems,
		ReturnedItems: limited.ReturnedItems,
		Hint:          limited.Hint,
	}, nil
}

// --- plan_write & apply_write ---

type planWriteInput struct {
	API     string         `json:"api" jsonschema:"Allowlisted write DSM API name"`
	Method  string         `json:"method" jsonschema:"Allowlisted write method name"`
	Version int            `json:"version,omitempty" jsonschema:"Optional API version; defaults to the catalogue default"`
	Params  map[string]any `json:"params,omitempty" jsonschema:"Parameters for the DSM write operation"`
}

type planWriteOutput struct {
	Plan     dsm.WritePlan `json:"plan"`
	NextStep string        `json:"next_step"`
}

func handlePlanWrite(ctx context.Context, client *dsm.Client, cfg *config.Config, in planWriteInput) (*mcp.CallToolResult, planWriteOutput, error) {
	if err := requireClient(client, cfg); err != nil {
		return nil, planWriteOutput{}, err
	}
	api := strings.TrimSpace(in.API)
	method := strings.TrimSpace(in.Method)
	if api == "" || method == "" {
		return nil, planWriteOutput{}, errors.New("api and method are required")
	}

	wp, err := client.PlanWrite(ctx, api, in.Version, method, in.Params)
	if err != nil {
		return nil, planWriteOutput{}, err
	}
	return nil, planWriteOutput{
		Plan:     wp,
		NextStep: "Show the plan summary, parameters, and any risk_note to the user and obtain explicit approval before calling apply_write with this plan_id.",
	}, nil
}

type applyWriteInput struct {
	PlanID   string `json:"plan_id" jsonschema:"Single-use plan_id returned by plan_write"`
	MaxBytes int    `json:"max_bytes,omitempty" jsonschema:"Maximum JSON response size in bytes (default 65536, max 262144)"`
}

type applyWriteOutput struct {
	PlanID    string `json:"plan_id"`
	API       string `json:"api"`
	Version   int    `json:"version"`
	Method    string `json:"method"`
	Data      any    `json:"data"`
	Truncated bool   `json:"truncated"`
	Hint      string `json:"hint,omitempty"`
}

func handleApplyWrite(ctx context.Context, client *dsm.Client, cfg *config.Config, in applyWriteInput) (*mcp.CallToolResult, applyWriteOutput, error) {
	if err := requireClient(client, cfg); err != nil {
		return nil, applyWriteOutput{}, err
	}
	planID := strings.TrimSpace(in.PlanID)
	if planID == "" {
		return nil, applyWriteOutput{}, errors.New("plan_id is required")
	}

	res, err := client.ApplyWrite(ctx, planID)
	if err != nil {
		return nil, applyWriteOutput{}, err
	}
	limited := dsm.LimitSize(res.Data, in.MaxBytes)
	return nil, applyWriteOutput{
		PlanID:    res.PlanID,
		API:       res.API,
		Version:   res.Version,
		Method:    res.Method,
		Data:      limited.Data,
		Truncated: limited.Truncated,
		Hint:      limited.Hint,
	}, nil
}

// --- nas_overview ---

type cpuSummary struct {
	Cores         int     `json:"cores,omitempty" jsonschema:"Physical CPU cores as DSM reports them; SMT CPUs may run twice as many threads"`
	Load1m        float64 `json:"load_1m,omitempty" jsonschema:"1-minute Linux load average in real units (DSM's value divided by 100), comparable to the core count"`
	Load5m        float64 `json:"load_5m,omitempty" jsonschema:"5-minute Linux load average in real units (DSM's value divided by 100)"`
	Load15m       float64 `json:"load_15m,omitempty" jsonschema:"15-minute Linux load average in real units (DSM's value divided by 100)"`
	LoadPerCore1m float64 `json:"load_per_core_1m,omitempty" jsonschema:"load_1m divided by cores; around 1.0 or more means the CPU is saturated"`
	UserPercent   float64 `json:"user_percent,omitempty"`
	SysPercent    float64 `json:"system_percent,omitempty"`
	OtherPercent  float64 `json:"other_percent,omitempty"`
}

type memorySummary struct {
	TotalMB     float64 `json:"total_mb,omitempty"`
	UsedPercent float64 `json:"used_percent,omitempty"`
	SwapPercent float64 `json:"swap_percent,omitempty"`
	AvailRealKB float64 `json:"avail_real_kb,omitempty"`
	CachedKB    float64 `json:"cached_kb,omitempty"`
	BufferKB    float64 `json:"buffer_kb,omitempty"`
	TotalRealKB float64 `json:"total_real_kb,omitempty"`
	TotalSwapKB float64 `json:"total_swap_kb,omitempty"`
	AvailSwapKB float64 `json:"avail_swap_kb,omitempty"`
}

type healthRuleSummary struct {
	ID          string `json:"id,omitempty"`
	Type        string `json:"type,omitempty"`
	Priority    string `json:"priority,omitempty"`
	Description string `json:"description,omitempty"`
}

type nasOverviewOutput struct {
	Model        string              `json:"model,omitempty"`
	DSMVersion   string              `json:"dsm_version,omitempty"`
	FirmwareDate string              `json:"firmware_date,omitempty"`
	Uptime       string              `json:"uptime,omitempty"`
	Time         string              `json:"time,omitempty"`
	TimeZone     string              `json:"time_zone,omitempty"`
	TemperatureC float64             `json:"temperature_c,omitempty"`
	TempWarning  bool                `json:"temperature_warning,omitempty"`
	CPU          *cpuSummary         `json:"cpu,omitempty"`
	Memory       *memorySummary      `json:"memory,omitempty"`
	HealthRules  []healthRuleSummary `json:"health_rules,omitempty"`
	Warnings     []string            `json:"warnings,omitempty"`
}

func handleNASOverview(ctx context.Context, client *dsm.Client, cfg *config.Config) (*mcp.CallToolResult, nasOverviewOutput, error) {
	if err := requireClient(client, cfg); err != nil {
		return nil, nasOverviewOutput{}, err
	}

	var out nasOverviewOutput
	successes := 0

	if sysRes, err := client.Call(ctx, "SYNO.Core.System", 3, "info", nil); err == nil {
		successes++
		if m, ok := sysRes.Data.(map[string]any); ok {
			out.Model = strVal(m, "model")
			out.DSMVersion = strVal(m, "firmware_ver")
			out.FirmwareDate = strVal(m, "firmware_date")
			out.Uptime = strVal(m, "up_time")
			out.Time = strVal(m, "time")
			out.TimeZone = strVal(m, "time_zone_desc", "time_zone")
			out.TemperatureC = floatVal(m, "sys_temp")
			out.TempWarning = boolVal(m, "temperature_warning") || boolVal(m, "sys_tempwarn")
			if cores := intVal(m, "cpu_cores"); cores > 0 {
				out.CPU = &cpuSummary{Cores: cores}
			}
			if ramMB := floatVal(m, "ram_size"); ramMB > 0 {
				out.Memory = &memorySummary{TotalMB: ramMB}
			}
		}
	} else {
		out.Warnings = append(out.Warnings, "SYNO.Core.System info: "+err.Error())
	}

	if utilRes, err := client.Call(ctx, "SYNO.Core.System.Utilization", 1, "get", nil); err == nil {
		successes++
		if m, ok := utilRes.Data.(map[string]any); ok {
			if cpuMap := mapVal(m, "cpu"); cpuMap != nil {
				if out.CPU == nil {
					out.CPU = &cpuSummary{}
				}
				// DSM reports load averages multiplied by 100 (1.27 arrives as 127).
				out.CPU.Load1m = dsmLoad(cpuMap, "1min_load")
				out.CPU.Load5m = dsmLoad(cpuMap, "5min_load")
				out.CPU.Load15m = dsmLoad(cpuMap, "15min_load")
				if out.CPU.Cores > 0 {
					out.CPU.LoadPerCore1m = round2(out.CPU.Load1m / float64(out.CPU.Cores))
				}
				out.CPU.UserPercent = floatVal(cpuMap, "user_load")
				out.CPU.SysPercent = floatVal(cpuMap, "system_load")
				out.CPU.OtherPercent = floatVal(cpuMap, "other_load")
			}
			if memMap := mapVal(m, "memory"); memMap != nil {
				if out.Memory == nil {
					out.Memory = &memorySummary{}
				}
				if out.Memory.TotalMB == 0 {
					out.Memory.TotalMB = floatVal(memMap, "memory_size")
				}
				out.Memory.UsedPercent = floatVal(memMap, "real_usage")
				out.Memory.SwapPercent = floatVal(memMap, "swap_usage")
				out.Memory.AvailRealKB = floatVal(memMap, "avail_real")
				out.Memory.CachedKB = floatVal(memMap, "cached")
				out.Memory.BufferKB = floatVal(memMap, "buffer")
				out.Memory.TotalRealKB = floatVal(memMap, "total_real")
				out.Memory.TotalSwapKB = floatVal(memMap, "total_swap")
				out.Memory.AvailSwapKB = floatVal(memMap, "avail_swap")
			}
		}
	} else {
		out.Warnings = append(out.Warnings, "SYNO.Core.System.Utilization get: "+err.Error())
	}

	if healthRes, err := client.Call(ctx, "SYNO.Core.System.SystemHealth", 1, "get", nil); err == nil {
		successes++
		if m := mapValAny(healthRes.Data); m != nil {
			if out.Uptime == "" {
				out.Uptime = strVal(m, "uptime")
			}
			if rule := mapVal(m, "rule"); rule != nil {
				out.HealthRules = append(out.HealthRules, healthRuleSummary{
					ID:          strVal(rule, "id"),
					Type:        strVal(rule, "type"),
					Priority:    strVal(rule, "priority"),
					Description: strVal(rule, "description"),
				})
			}
		}
	} else {
		out.Warnings = append(out.Warnings, "SYNO.Core.System.SystemHealth get: "+err.Error())
	}

	if successes == 0 {
		return nil, nasOverviewOutput{}, fmt.Errorf("all NAS overview calls failed: %s", strings.Join(out.Warnings, "; "))
	}
	return nil, out, nil
}

// --- storage_summary ---

type volumeSummary struct {
	ID         string  `json:"id"`
	Status     string  `json:"status"`
	FSType     string  `json:"fs_type,omitempty"`
	RAIDType   string  `json:"raid_type,omitempty"`
	PoolPath   string  `json:"pool_path,omitempty"`
	TotalBytes int64   `json:"total_bytes,omitempty"`
	UsedBytes  int64   `json:"used_bytes,omitempty"`
	UsedPct    float64 `json:"used_percent,omitempty"`
}

type poolSummary struct {
	ID         string   `json:"id"`
	Status     string   `json:"status"`
	RAIDType   string   `json:"raid_type,omitempty"`
	TotalBytes int64    `json:"total_bytes,omitempty"`
	UsedBytes  int64    `json:"used_bytes,omitempty"`
	Disks      []string `json:"disks,omitempty"`
}

type diskSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Model       string `json:"model,omitempty"`
	Vendor      string `json:"vendor,omitempty"`
	DiskType    string `json:"disk_type,omitempty"`
	IsSSD       bool   `json:"is_ssd"`
	SizeBytes   int64  `json:"size_bytes,omitempty"`
	Status      string `json:"status,omitempty"`
	SmartStatus string `json:"smart_status,omitempty"`
	TempC       int    `json:"temp_c,omitempty"`
	RemainLife  int    `json:"remain_life,omitempty"`
}

type storageSummaryOutput struct {
	Volumes       []volumeSummary `json:"volumes"`
	StoragePools  []poolSummary   `json:"storage_pools"`
	Disks         []diskSummary   `json:"disks"`
	SSDCacheCount int             `json:"ssd_cache_count"`
}

func handleStorageSummary(ctx context.Context, client *dsm.Client, cfg *config.Config) (*mcp.CallToolResult, storageSummaryOutput, error) {
	if err := requireClient(client, cfg); err != nil {
		return nil, storageSummaryOutput{}, err
	}
	res, err := client.Call(ctx, "SYNO.Storage.CGI.Storage", 1, "load_info", nil)
	if err != nil {
		return nil, storageSummaryOutput{}, err
	}

	root := mapValAny(res.Data)
	out := storageSummaryOutput{
		Volumes:       []volumeSummary{},
		StoragePools:  []poolSummary{},
		Disks:         []diskSummary{},
		SSDCacheCount: len(sliceVal(root, "ssdCaches")),
	}

	for _, item := range sliceVal(root, "volumes") {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		sz := mapVal(m, "size")
		total := int64Val(sz, "total")
		used := int64Val(sz, "used")
		pct := 0.0
		if total > 0 {
			pct = float64(int64(float64(used)/float64(total)*1000+0.5)) / 10
		}
		out.Volumes = append(out.Volumes, volumeSummary{
			ID:         strVal(m, "id"),
			Status:     strVal(m, "status"),
			FSType:     strVal(m, "fs_type"),
			RAIDType:   strVal(m, "raidType"),
			PoolPath:   strVal(m, "pool_path"),
			TotalBytes: total,
			UsedBytes:  used,
			UsedPct:    pct,
		})
	}

	for _, item := range sliceVal(root, "storagePools") {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		sz := mapVal(m, "size")
		out.StoragePools = append(out.StoragePools, poolSummary{
			ID:         strVal(m, "id"),
			Status:     strVal(m, "status"),
			RAIDType:   strVal(m, "raidType"),
			TotalBytes: int64Val(sz, "total"),
			UsedBytes:  int64Val(sz, "used"),
			Disks:      stringSliceVal(m, "disks"),
		})
	}

	for _, item := range sliceVal(root, "disks") {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		out.Disks = append(out.Disks, diskSummary{
			ID:          strVal(m, "id"),
			Name:        strVal(m, "name", "longName"),
			Model:       strings.TrimSpace(strVal(m, "model")),
			Vendor:      strings.TrimSpace(strVal(m, "vendor")),
			DiskType:    strVal(m, "diskType"),
			IsSSD:       boolVal(m, "isSsd"),
			SizeBytes:   int64Val(m, "size_total"),
			Status:      strVal(m, "status"),
			SmartStatus: strVal(m, "smart_status"),
			TempC:       intVal(m, "temp"),
			RemainLife:  intVal(m, "remain_life"),
		})
	}

	return nil, out, nil
}

// --- list_packages & list_containers ---

type listFilteredInput struct {
	Status string `json:"status,omitempty" jsonschema:"Optional status filter: all, running, or stopped"`
	Query  string `json:"query,omitempty" jsonschema:"Optional case-insensitive substring filter on ID, name, or description"`
}

type packageSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Status      string `json:"status,omitempty"`
	Startable   bool   `json:"startable,omitempty"`
	Description string `json:"description,omitempty"`
}

type listPackagesOutput struct {
	Total    int              `json:"total"`
	Matching int              `json:"matching"`
	Packages []packageSummary `json:"packages"`
}

func handleListPackages(ctx context.Context, client *dsm.Client, cfg *config.Config, in listFilteredInput) (*mcp.CallToolResult, listPackagesOutput, error) {
	if err := requireClient(client, cfg); err != nil {
		return nil, listPackagesOutput{}, err
	}
	res, err := client.Call(ctx, "SYNO.Core.Package", 2, "list", map[string]any{
		"additional": `["status","description","startable"]`,
	})
	if err != nil {
		return nil, listPackagesOutput{}, err
	}

	root := mapValAny(res.Data)
	rawPkgs := sliceVal(root, "packages")
	statusFilter := strings.ToLower(strings.TrimSpace(in.Status))
	queryFilter := strings.ToLower(strings.TrimSpace(in.Query))

	pkgs := make([]packageSummary, 0, len(rawPkgs))
	for _, item := range rawPkgs {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		add := mapVal(m, "additional")
		st := strVal(add, "status")
		if statusFilter != "" && statusFilter != "all" && strings.ToLower(st) != statusFilter {
			continue
		}
		p := packageSummary{
			ID:          strVal(m, "id"),
			Name:        strVal(m, "name"),
			Version:     strVal(m, "version"),
			Status:      st,
			Startable:   boolVal(add, "startable"),
			Description: strVal(add, "description"),
		}
		if queryFilter != "" {
			hay := strings.ToLower(p.ID + " " + p.Name + " " + p.Description)
			if !strings.Contains(hay, queryFilter) {
				continue
			}
		}
		pkgs = append(pkgs, p)
	}

	return nil, listPackagesOutput{
		Total:    len(rawPkgs),
		Matching: len(pkgs),
		Packages: pkgs,
	}, nil
}

type containerSummary struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Image     string `json:"image,omitempty"`
	Status    string `json:"status,omitempty"`
	UpStatus  string `json:"up_status,omitempty"`
	IsPackage bool   `json:"is_package,omitempty"`
}

type projectSummary struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Status        string `json:"status,omitempty"`
	State         string `json:"state,omitempty"`
	Path          string `json:"path,omitempty"`
	ServicesCount int    `json:"services_count,omitempty"`
}

type listContainersOutput struct {
	DockerInstalled bool               `json:"docker_installed"`
	TotalContainers int                `json:"total_containers"`
	Containers      []containerSummary `json:"containers"`
	Projects        []projectSummary   `json:"projects"`
	Note            string             `json:"note,omitempty"`
}

func handleListContainers(ctx context.Context, client *dsm.Client, cfg *config.Config, in listFilteredInput) (*mcp.CallToolResult, listContainersOutput, error) {
	if err := requireClient(client, cfg); err != nil {
		return nil, listContainersOutput{}, err
	}

	statusFilter := strings.ToLower(strings.TrimSpace(in.Status))
	queryFilter := strings.ToLower(strings.TrimSpace(in.Query))

	out := listContainersOutput{
		DockerInstalled: true,
		Containers:      []containerSummary{},
		Projects:        []projectSummary{},
	}

	cRes, err := client.Call(ctx, "SYNO.Docker.Container", 1, "list", map[string]any{
		"type":   "all",
		"limit":  200,
		"offset": 0,
	})
	if err != nil {
		var apiErr *dsm.APIError
		if errors.As(err, &apiErr) && apiErr.Code == 102 {
			out.DockerInstalled = false
			out.Note = "Container Manager (SYNO.Docker.Container) is not installed or enabled on this NAS."
			return nil, out, nil
		}
		return nil, listContainersOutput{}, err
	}

	cRoot := mapValAny(cRes.Data)
	rawContainers := sliceVal(cRoot, "containers")
	out.TotalContainers = len(rawContainers)

	for _, item := range rawContainers {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		st := strVal(m, "status")
		if statusFilter != "" && statusFilter != "all" {
			running := strings.EqualFold(st, "running")
			if (statusFilter == "running" && !running) || (statusFilter == "stopped" && running) {
				continue
			}
		}
		id := strVal(m, "id")
		if len(id) > 12 {
			id = id[:12]
		}
		cs := containerSummary{
			ID:        id,
			Name:      strVal(m, "name"),
			Image:     strVal(m, "image", "Image"),
			Status:    st,
			UpStatus:  strVal(m, "up_status"),
			IsPackage: boolVal(m, "is_package"),
		}
		if queryFilter != "" {
			hay := strings.ToLower(cs.ID + " " + cs.Name + " " + cs.Image)
			if !strings.Contains(hay, queryFilter) {
				continue
			}
		}
		out.Containers = append(out.Containers, cs)
	}

	if pRes, err := client.Call(ctx, "SYNO.Docker.Project", 1, "list", nil); err == nil {
		if pRoot := mapValAny(pRes.Data); pRoot != nil {
			keys := make([]string, 0, len(pRoot))
			for k := range pRoot {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				m, ok := pRoot[k].(map[string]any)
				if !ok {
					continue
				}
				ps := projectSummary{
					ID:            strVal(m, "id"),
					Name:          strVal(m, "name"),
					Status:        strVal(m, "status"),
					State:         strVal(m, "state"),
					Path:          strVal(m, "path"),
					ServicesCount: len(mapVal(m, "services")),
				}
				if ps.ID == "" {
					ps.ID = k
				}
				if queryFilter != "" {
					hay := strings.ToLower(ps.ID + " " + ps.Name + " " + ps.Path)
					if !strings.Contains(hay, queryFilter) {
						continue
					}
				}
				out.Projects = append(out.Projects, ps)
			}
		}
	}

	return nil, out, nil
}

// --- JSON map extraction helpers ---

func mapValAny(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func mapVal(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	sub, _ := m[key].(map[string]any)
	return sub
}

func sliceVal(m map[string]any, key string) []any {
	if m == nil {
		return nil
	}
	s, _ := m[key].([]any)
	return s
}

func stringSliceVal(m map[string]any, key string) []string {
	raw := sliceVal(m, key)
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func strVal(m map[string]any, keys ...string) string {
	if m == nil {
		return ""
	}
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			if s, ok := v.(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

func boolVal(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	switch v := m[key].(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(v, "true") || v == "1"
	case float64:
		return v != 0
	default:
		return false
	}
}

// dsmLoad converts a load average from SYNO.Core.System.Utilization, which
// DSM scales by 100, into the real Linux load average.
func dsmLoad(m map[string]any, key string) float64 {
	return round2(floatVal(m, key) / 100)
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func floatVal(m map[string]any, key string) float64 {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f
	default:
		return 0
	}
}

func intVal(m map[string]any, key string) int {
	return int(floatVal(m, key))
}

func int64Val(m map[string]any, key string) int64 {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case int:
		return int64(v)
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		return n
	default:
		return 0
	}
}
