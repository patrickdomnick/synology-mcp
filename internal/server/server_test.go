package server

import (
	"encoding/json"
	"encoding/pem"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/patrickdomnick/synology-mcp/internal/config"
	"github.com/patrickdomnick/synology-mcp/internal/dsm"
)

const testToken = "made-up-token-for-tests-only-0123456789"

func testServer(t *testing.T) *httptest.Server {
	t.Helper()
	cfg := &config.Config{Token: testToken, Missing: []string{"something"}}
	ts := httptest.NewServer(Handler(cfg, nil, "test", slog.New(slog.DiscardHandler)))
	t.Cleanup(ts.Close)
	return ts
}

func testServerWithMockDSM(t *testing.T, allowWrites bool) (*httptest.Server, *dsm.Client) {
	t.Helper()
	dsmSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("ParseForm: %v", err)
		}
		api := r.PostForm.Get("api")
		method := r.PostForm.Get("method")
		w.Header().Set("Content-Type", "application/json")

		if fakePhotos != nil && fakePhotos.answer(w, r.PostForm) {
			return
		}
		var data any
		switch api + ":" + method {
		case "SYNO.API.Info:query":
			data = map[string]any{
				"SYNO.Core.System":               map[string]any{"path": "entry.cgi", "minVersion": 1, "maxVersion": 3},
				"SYNO.Storage.CGI.Storage":       map[string]any{"path": "entry.cgi", "minVersion": 1, "maxVersion": 1},
				"SYNO.Core.Package":              map[string]any{"path": "entry.cgi", "minVersion": 1, "maxVersion": 2},
				"SYNO.Docker.Container":          map[string]any{"path": "entry.cgi", "minVersion": 1, "maxVersion": 1},
				"SYNO.Docker.Project":            map[string]any{"path": "entry.cgi", "minVersion": 1, "maxVersion": 1},
				"SYNO.Core.Hardware.BeepControl": map[string]any{"path": "entry.cgi", "minVersion": 1, "maxVersion": 1},
				"SYNO.FotoTeam.Browse.Item":      map[string]any{"path": "entry.cgi", "minVersion": 1, "maxVersion": 7},
				"SYNO.Unknown.WriteExample":      map[string]any{"path": "entry.cgi", "minVersion": 1, "maxVersion": 1},
			}
		case "SYNO.API.Auth:login":
			data = map[string]any{"sid": "mock-sid-012345", "synotoken": "mock-syno-token"}
		case "SYNO.API.Auth:logout":
			data = map[string]any{}
		case "SYNO.Core.Hardware.BeepControl:stop":
			data = map[string]any{"silenced": true}
		case "SYNO.Core.System:info":
			data = map[string]any{
				"model":               "DS920+",
				"firmware_ver":        "DSM 7.2-64570",
				"firmware_date":       "2024/01/01",
				"up_time":             "10:00:00",
				"sys_temp":            38,
				"temperature_warning": false,
				"cpu_cores":           4,
				"ram_size":            4096,
			}
		case "SYNO.Core.System.Utilization:get":
			data = map[string]any{
				"cpu":    map[string]any{"1min_load": 129.0, "5min_load": 147, "15min_load": "133", "user_load": 5.0, "system_load": 2.0},
				"memory": map[string]any{"memory_size": 4096, "real_usage": 45.0},
			}
		case "SYNO.Core.System.SystemHealth:get":
			data = map[string]any{
				"uptime": "10:00:00",
				"rule":   map[string]any{"id": "ok", "type": "normal", "priority": "info", "description": "Healthy"},
			}
		case "SYNO.Storage.CGI.Storage:load_info":
			data = map[string]any{
				"volumes": []any{
					map[string]any{"id": "volume_1", "status": "normal", "fs_type": "btrfs", "raidType": "shr", "size": map[string]any{"total": "1000", "used": "250"}},
				},
				"storagePools": []any{
					map[string]any{"id": "reuse_1", "status": "normal", "raidType": "shr", "disks": []any{"sata1", "sata2"}, "size": map[string]any{"total": "1000", "used": "250"}},
				},
				"disks": []any{
					map[string]any{"id": "sata1", "name": "Drive 1", "model": "ExampleDisk", "size_total": "1000", "status": "normal", "smart_status": "normal", "temp": 34},
				},
				"ssdCaches": []any{},
			}
		case "SYNO.Core.Package:list":
			data = map[string]any{
				"packages": []any{
					map[string]any{"id": "ContainerManager", "name": "Container Manager", "version": "20.10.23", "additional": map[string]any{"status": "running", "description": "Containers", "startable": true}},
					map[string]any{"id": "HyperBackup", "name": "Hyper Backup", "version": "4.1.0", "additional": map[string]any{"status": "stopped", "description": "Backups", "startable": true}},
				},
			}
		case "SYNO.Docker.Container:list":
			data = map[string]any{
				"containers": []any{
					map[string]any{"id": "abcdef1234567890", "name": "web-app", "Image": "nginx:stable", "status": "running", "up_status": "Up 2 hours"},
					map[string]any{"id": "fedcba0987654321", "name": "worker", "image": "alpine:latest", "status": "exited", "up_status": "Exited"},
				},
			}
		case "SYNO.Docker.Project:list":
			data = map[string]any{
				"proj-1": map[string]any{"id": "proj-1", "name": "stack", "status": "RUNNING", "state": "running", "path": "/docker/stack", "services": map[string]any{"web": map[string]any{}}},
			}
		case "SYNO.LogCenter.Log:list":
			items := make([]any, 40)
			for i := range items {
				items[i] = map[string]any{"id": i, "msg": strings.Repeat("log-entry-", 10)}
			}
			data = map[string]any{"total": 40, "items": items}
		case "SYNO.FotoTeam.Browse.Item:list", "SYNO.FotoTeam.Search.Search:list_item", "SYNO.FotoTeam.Browse.Item:get",
			"SYNO.FotoTeam.Browse.Folder:get", "SYNO.FotoTeam.Browse.Folder:list", "SYNO.FotoTeam.Thumbnail:get":
			if mockPhotos(w, r.PostForm, api+":"+method, &data) {
				return
			}
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": map[string]any{"code": 103}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
	}))
	t.Cleanup(dsmSrv.Close)

	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: dsmSrv.Certificate().Raw})
	u, err := url.Parse(dsmSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		Token:       testToken,
		AllowWrites: allowWrites,
		FileFolders: []string{"/photo/Docs"},
		UpstreamURL: u,
		UpstreamSecrets: map[string]config.Secret{
			"synology_username": "mcp-reader",
			"synology_password": "example-password-123",
		},
		UpstreamCA: caPEM,
	}
	client, err := dsm.NewClient(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(Handler(cfg, client, "test", slog.New(slog.DiscardHandler)))
	t.Cleanup(ts.Close)
	return ts, client
}

func TestRejectsBadTokens(t *testing.T) {
	ts := testServer(t)
	for name, header := range map[string]string{
		"none":         "",
		"wrong":        "Bearer nope",
		"empty bearer": "Bearer ",
		"wrong scheme": "Basic " + testToken,
	} {
		t.Run(name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/mcp", strings.NewReader("{}"))
			if err != nil {
				t.Fatal(err)
			}
			if header != "" {
				req.Header.Set("Authorization", header)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusUnauthorized {
				t.Errorf("status = %d, want 401", resp.StatusCode)
			}
		})
	}
}

func TestHealthzIsOpen(t *testing.T) {
	resp, err := http.Get(testServer(t).URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
}

type withToken struct{}

func (withToken) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+testToken)
	return http.DefaultTransport.RoundTrip(r)
}

// TestStatusTool goes through a real MCP client, so it covers the whole path.
func TestStatusTool(t *testing.T) {
	ts := testServer(t)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint:             ts.URL + "/mcp",
		HTTPClient:           &http.Client{Transport: withToken{}},
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	tools, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("tool %s is not marked read-only", tool.Name)
		}
	}

	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "server_status"})
	if err != nil {
		t.Fatal(err)
	}
	var got statusOutput
	decodeStructured(t, res, &got)
	if got.Version != "test" || got.Mode != "read-only" || got.WritesEnabled || got.UpstreamConfigured || got.CatalogEndpoints == 0 || got.WriteEndpoints == 0 {
		t.Errorf("unexpected status: %+v", got)
	}
	if len(tools.Tools) != 14 {
		t.Errorf("expected 14 read-only tools when ALLOW_WRITES=false, got %d", len(tools.Tools))
	}
}

func TestAllMCPToolsWithMockDSM(t *testing.T) {
	ts, dsmClient := testServerWithMockDSM(t, false)
	defer func() { _ = dsmClient.Close(t.Context()) }()

	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	session, err := mcpClient.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint:             ts.URL + "/mcp",
		HTTPClient:           &http.Client{Transport: withToken{}},
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	// 1. search_endpoints (including uncatalogued)
	searchRes, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "search_endpoints",
		Arguments: map[string]any{"query": "WriteExample", "include_uncatalogued": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	var searchOut searchEndpointsOutput
	decodeStructured(t, searchRes, &searchOut)
	if !searchOut.Discovered || len(searchOut.Uncatalogued) != 1 || searchOut.Uncatalogued[0].Callable {
		t.Errorf("unexpected search_endpoints output: %+v", searchOut)
	}

	// 2. describe_endpoint
	descRes, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "describe_endpoint",
		Arguments: map[string]any{"api": "SYNO.Core.System", "method": "info"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var descOut describeEndpointOutput
	decodeStructured(t, descRes, &descOut)
	if !descOut.Callable || len(descOut.Endpoints) != 1 || descOut.Discovered == nil {
		t.Errorf("unexpected describe_endpoint output: %+v", descOut)
	}

	// 3. call_endpoint refuses unallowlisted method
	refusedRes, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "call_endpoint",
		Arguments: map[string]any{"api": "SYNO.Core.System", "method": "reboot"},
	})
	if err == nil && (refusedRes == nil || !refusedRes.IsError) {
		t.Fatalf("expected call_endpoint to refuse disallowed method")
	}

	// 4. call_endpoint enforces max_bytes truncation
	callRes, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "call_endpoint",
		Arguments: map[string]any{"api": "SYNO.LogCenter.Log", "method": "list", "max_bytes": 1024},
	})
	if err != nil {
		t.Fatal(err)
	}
	var callOut callEndpointOutput
	decodeStructured(t, callRes, &callOut)
	if !callOut.Truncated || callOut.TotalItems != 40 || callOut.ReturnedItems >= 40 {
		t.Errorf("expected truncation on log call, got %+v", callOut)
	}

	// 5. nas_overview
	ovRes, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "nas_overview"})
	if err != nil {
		t.Fatal(err)
	}
	var ovOut nasOverviewOutput
	decodeStructured(t, ovRes, &ovOut)
	if ovOut.Model != "DS920+" || ovOut.CPU == nil || ovOut.CPU.Cores != 4 || ovOut.Memory == nil || ovOut.Memory.UsedPercent != 45 {
		t.Errorf("unexpected nas_overview: %+v", ovOut)
	}
	// DSM scales load averages by 100; the tool must report real units.
	if c := ovOut.CPU; c != nil && (c.Load1m != 1.29 || c.Load5m != 1.47 || c.Load15m != 1.33 || c.LoadPerCore1m != 0.32) {
		t.Errorf("load averages not in real units: %+v", *c)
	}

	// 6. storage_summary
	stRes, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "storage_summary"})
	if err != nil {
		t.Fatal(err)
	}
	var stOut storageSummaryOutput
	decodeStructured(t, stRes, &stOut)
	if len(stOut.Volumes) != 1 || stOut.Volumes[0].UsedPct != 25 || len(stOut.Disks) != 1 {
		t.Errorf("unexpected storage_summary: %+v", stOut)
	}

	// 7. list_packages (filtered)
	pkgRes, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "list_packages",
		Arguments: map[string]any{"status": "running"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var pkgOut listPackagesOutput
	decodeStructured(t, pkgRes, &pkgOut)
	if pkgOut.Total != 2 || pkgOut.Matching != 1 || pkgOut.Packages[0].ID != "ContainerManager" {
		t.Errorf("unexpected list_packages: %+v", pkgOut)
	}

	// 8. list_containers
	ctrRes, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "list_containers",
		Arguments: map[string]any{"status": "running"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var ctrOut listContainersOutput
	decodeStructured(t, ctrRes, &ctrOut)
	if !ctrOut.DockerInstalled || ctrOut.TotalContainers != 2 || len(ctrOut.Containers) != 1 || len(ctrOut.Projects) != 1 {
		t.Errorf("unexpected list_containers: %+v", ctrOut)
	}
}

func TestTwoStepWriteToolsWithMockDSM(t *testing.T) {
	ts, dsmClient := testServerWithMockDSM(t, true)
	defer func() { _ = dsmClient.Close(t.Context()) }()

	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	session, err := mcpClient.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint:             ts.URL + "/mcp",
		HTTPClient:           &http.Client{Transport: withToken{}},
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	tools, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 25 {
		t.Fatalf("expected 25 tools when ALLOW_WRITES=true, got %d", len(tools.Tools))
	}
	byName := make(map[string]*mcp.Tool, len(tools.Tools))
	for _, tool := range tools.Tools {
		byName[tool.Name] = tool
	}
	if byName["plan_write"] == nil || !byName["plan_write"].Annotations.ReadOnlyHint {
		t.Errorf("plan_write must exist and have ReadOnlyHint=true")
	}
	if byName["apply_write"] == nil || byName["apply_write"].Annotations.ReadOnlyHint {
		t.Errorf("apply_write must exist and have ReadOnlyHint=false")
	}

	// server_status reports read-write mode
	stRes, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "server_status"})
	if err != nil {
		t.Fatal(err)
	}
	var st statusOutput
	decodeStructured(t, stRes, &st)
	if st.Mode != "read-write" || !st.WritesEnabled {
		t.Errorf("unexpected status in read-write mode: %+v", st)
	}

	// call_endpoint still refuses write endpoints even when ALLOW_WRITES=true
	refused, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "call_endpoint",
		Arguments: map[string]any{"api": "SYNO.Core.Hardware.BeepControl", "method": "stop"},
	})
	if err == nil && (refused == nil || !refused.IsError) {
		t.Fatal("call_endpoint must refuse write endpoint even when ALLOW_WRITES=true")
	}

	// Step 1: plan_write
	planRes, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "plan_write",
		Arguments: map[string]any{"api": "SYNO.Core.Hardware.BeepControl", "method": "stop"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var planOut planWriteOutput
	decodeStructured(t, planRes, &planOut)
	if planOut.Plan.PlanID == "" {
		t.Fatal("expected non-empty plan_id")
	}

	// Step 2: apply_write
	applyRes, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "apply_write",
		Arguments: map[string]any{"plan_id": planOut.Plan.PlanID},
	})
	if err != nil {
		t.Fatal(err)
	}
	var applyOut applyWriteOutput
	decodeStructured(t, applyRes, &applyOut)
	if applyOut.PlanID != planOut.Plan.PlanID || applyOut.API != "SYNO.Core.Hardware.BeepControl" {
		t.Errorf("unexpected apply_write output: %+v", applyOut)
	}

	// Reusing plan_id must fail
	reused, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "apply_write",
		Arguments: map[string]any{"plan_id": planOut.Plan.PlanID},
	})
	if err == nil && (reused == nil || !reused.IsError) {
		t.Fatal("reusing plan_id must fail")
	}
}

func decodeStructured(t *testing.T, res *mcp.CallToolResult, dst any) {
	t.Helper()
	if res.IsError {
		t.Fatalf("tool returned error result: %+v", res.Content)
	}
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, dst); err != nil {
		t.Fatal(err)
	}
}
