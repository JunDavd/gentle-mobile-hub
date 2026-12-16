package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JunDavd/gentle-mobile-hub/internal/artifacts"
	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type mockDeviceManager struct {
	mu           sync.Mutex
	listFn       func(ctx context.Context, platform domain.Platform) ([]domain.Device, error)
	bootFn       func(ctx context.Context, platform domain.Platform, idOrName string) (domain.BootResult, error)
	installFn    func(ctx context.Context, platform domain.Platform, deviceID, artifactPath string) error
	shutdownFn   func(ctx context.Context, platform domain.Platform, deviceID string) error
	touched      []string
	installedArg struct {
		platform     domain.Platform
		deviceID     string
		artifactPath string
	}
	shutdownArg struct {
		platform domain.Platform
		deviceID string
	}
}

func (m *mockDeviceManager) List(ctx context.Context, platform domain.Platform) ([]domain.Device, error) {
	if m.listFn != nil {
		return m.listFn(ctx, platform)
	}
	return nil, nil
}

func (m *mockDeviceManager) Boot(ctx context.Context, platform domain.Platform, idOrName string) (domain.BootResult, error) {
	if m.bootFn != nil {
		return m.bootFn(ctx, platform, idOrName)
	}
	return domain.BootResult{}, nil
}

func (m *mockDeviceManager) Install(ctx context.Context, platform domain.Platform, deviceID, artifactPath string) error {
	m.mu.Lock()
	m.installedArg.platform = platform
	m.installedArg.deviceID = deviceID
	m.installedArg.artifactPath = artifactPath
	m.mu.Unlock()
	if m.installFn != nil {
		return m.installFn(ctx, platform, deviceID, artifactPath)
	}
	return nil
}

func (m *mockDeviceManager) Shutdown(ctx context.Context, platform domain.Platform, deviceID string) error {
	m.mu.Lock()
	m.shutdownArg.platform = platform
	m.shutdownArg.deviceID = deviceID
	m.mu.Unlock()
	if m.shutdownFn != nil {
		return m.shutdownFn(ctx, platform, deviceID)
	}
	return nil
}

func (m *mockDeviceManager) Touch(deviceID string) {
	m.mu.Lock()
	m.touched = append(m.touched, deviceID)
	m.mu.Unlock()
}

func (m *mockDeviceManager) Touched() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.touched)
}

func (m *mockDeviceManager) Doctor(context.Context) []domain.DoctorCheck { return nil }
func (m *mockDeviceManager) Close(context.Context) error                 { return nil }

type mockUIDriver struct {
	mu      sync.Mutex
	lastReq domain.ActionRequest
	execFn  func(ctx context.Context, req domain.ActionRequest) (domain.ActionResult, error)
}

func (m *mockUIDriver) Execute(ctx context.Context, req domain.ActionRequest) (domain.ActionResult, error) {
	m.mu.Lock()
	m.lastReq = req
	m.mu.Unlock()
	if m.execFn != nil {
		return m.execFn(ctx, req)
	}
	return domain.ActionResult{Output: "ok"}, nil
}

func (m *mockUIDriver) LastRequest() domain.ActionRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastReq
}

func (m *mockUIDriver) Doctor(context.Context) domain.DoctorCheck {
	return domain.DoctorCheck{Name: "agent-device", OK: true}
}

type bearerRoundTripper struct {
	token string
	base  http.RoundTripper
}

func (rt *bearerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	if rt.token != "" {
		clone.Header.Set("Authorization", "Bearer "+rt.token)
	}
	return rt.base.RoundTrip(clone)
}

func TestBearerAuthMiddleware(t *testing.T) {
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	tests := []struct {
		name       string
		token      string
		authHeader string
		wantStatus int
	}{
		{
			name:       "empty token allows unauthenticated request",
			token:      "",
			authHeader: "",
			wantStatus: http.StatusOK,
		},
		{
			name:       "valid bearer token accepted",
			token:      "secret-token-123",
			authHeader: "Bearer secret-token-123",
			wantStatus: http.StatusOK,
		},
		{
			name:       "missing authorization header rejected",
			token:      "secret-token-123",
			authHeader: "",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "wrong bearer token rejected",
			token:      "secret-token-123",
			authHeader: "Bearer wrong-token",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "non-bearer scheme rejected",
			token:      "secret-token-123",
			authHeader: "Basic secret-token-123",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "extra whitespace in token rejected",
			token:      "secret-token-123",
			authHeader: "Bearer  secret-token-123",
			wantStatus: http.StatusUnauthorized,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := BearerAuth(tt.token, okHandler)
			req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
			if tt.authHeader != "" {
				req.Header.Set("Authorization", tt.authHeader)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body=%q)", rec.Code, tt.wantStatus, rec.Body.String())
			}
			if tt.wantStatus == http.StatusUnauthorized {
				if got := rec.Header().Get("WWW-Authenticate"); got != `Bearer realm="gentle-mobile-hub"` {
					t.Errorf("WWW-Authenticate = %q, want %q", got, `Bearer realm="gentle-mobile-hub"`)
				}
				var body map[string]string
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatalf("expected JSON error body, got %q: %v", rec.Body.String(), err)
				}
				if body["error"] != "unauthorized" {
					t.Errorf("error body = %q, want %q", body["error"], "unauthorized")
				}
			}
		})
	}
}

func TestHealthzAndRouteAuth(t *testing.T) {
	store, err := artifacts.NewStore(t.TempDir(), 1024)
	if err != nil {
		t.Fatalf("NewStore() error: %v", err)
	}
	defer store.Close()

	const token = "super-secret-token"
	srv := httptest.NewServer(NewHandler(Options{
		Version:          "0.1.0-test",
		Token:            token,
		MaxArtifactBytes: 1024,
		Devices:          &mockDeviceManager{},
		UI:               &mockUIDriver{},
		Artifacts:        store,
	}))
	defer srv.Close()

	t.Run("healthz returns 200 without auth", func(t *testing.T) {
		resp, err := http.Get(srv.URL + "/healthz")
		if err != nil {
			t.Fatalf("GET /healthz error: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		var payload map[string]string
		if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
			t.Fatalf("decode /healthz JSON: %v", err)
		}
		if payload["status"] != "ok" || payload["version"] != "0.1.0-test" {
			t.Errorf("/healthz payload = %+v, want status=ok version=0.1.0-test", payload)
		}
	})

	t.Run("protected routes reject missing and wrong tokens", func(t *testing.T) {
		cases := []struct {
			method string
			path   string
		}{
			{http.MethodPost, "/mcp"},
			{http.MethodPost, "/v1/artifacts"},
			{http.MethodDelete, "/v1/artifacts/0123456789abcdef0123456789abcdef"},
		}
		for _, tc := range cases {
			for _, auth := range []string{"", "Bearer invalid"} {
				req, err := http.NewRequest(tc.method, srv.URL+tc.path, strings.NewReader("{}"))
				if err != nil {
					t.Fatalf("NewRequest error: %v", err)
				}
				if auth != "" {
					req.Header.Set("Authorization", auth)
				}
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatalf("%s %s error: %v", tc.method, tc.path, err)
				}
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusUnauthorized {
					t.Errorf("%s %s (auth=%q) status = %d, want 401", tc.method, tc.path, auth, resp.StatusCode)
				}
			}
		}
	})
}

func TestArtifactHTTPEndpoints(t *testing.T) {
	baseDir := t.TempDir()
	const maxBytes = 64
	store, err := artifacts.NewStore(baseDir, maxBytes)
	if err != nil {
		t.Fatalf("NewStore() error: %v", err)
	}
	defer store.Close()

	const token = "artifact-token"
	srv := httptest.NewServer(NewHandler(Options{
		Version:          "0.1.0",
		Token:            token,
		MaxArtifactBytes: maxBytes,
		Devices:          &mockDeviceManager{},
		UI:               &mockUIDriver{},
		Artifacts:        store,
	}))
	defer srv.Close()

	t.Run("valid multipart apk upload returns 201 without leaking path and delete returns 204", func(t *testing.T) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		part, err := mw.CreateFormFile("file", "../../nested/sample.apk")
		if err != nil {
			t.Fatalf("CreateFormFile: %v", err)
		}
		payload := []byte("apk-binary-content")
		if _, err := part.Write(payload); err != nil {
			t.Fatalf("part.Write: %v", err)
		}
		if err := mw.Close(); err != nil {
			t.Fatalf("mw.Close: %v", err)
		}

		req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/artifacts", &body)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", mw.FormDataContentType())

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST /v1/artifacts: %v", err)
		}
		rawResp, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("status = %d, want 201 (body=%s)", resp.StatusCode, rawResp)
		}
		if strings.Contains(string(rawResp), baseDir) || strings.Contains(strings.ToLower(string(rawResp)), `"path"`) {
			t.Fatalf("response leaked local filesystem path: %s", rawResp)
		}

		var art domain.Artifact
		if err := json.Unmarshal(rawResp, &art); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		if art.ID == "" || art.Filename != "sample.apk" || art.SizeBytes != int64(len(payload)) {
			t.Fatalf("unexpected artifact response: %+v", art)
		}

		// Delete uploaded artifact.
		delReq, _ := http.NewRequest(http.MethodDelete, srv.URL+"/v1/artifacts/"+art.ID, nil)
		delReq.Header.Set("Authorization", "Bearer "+token)
		delResp, err := http.DefaultClient.Do(delReq)
		if err != nil {
			t.Fatalf("DELETE /v1/artifacts: %v", err)
		}
		_ = delResp.Body.Close()
		if delResp.StatusCode != http.StatusNoContent {
			t.Fatalf("DELETE status = %d, want 204", delResp.StatusCode)
		}

		// Second delete returns 404.
		delReq2, _ := http.NewRequest(http.MethodDelete, srv.URL+"/v1/artifacts/"+art.ID, nil)
		delReq2.Header.Set("Authorization", "Bearer "+token)
		delResp2, err := http.DefaultClient.Do(delReq2)
		if err != nil {
			t.Fatalf("second DELETE /v1/artifacts: %v", err)
		}
		_ = delResp2.Body.Close()
		if delResp2.StatusCode != http.StatusNotFound {
			t.Fatalf("second DELETE status = %d, want 404", delResp2.StatusCode)
		}
	})

	t.Run("raw upload with X-Filename header succeeds", func(t *testing.T) {
		payload := []byte("raw-ipa-bytes")
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/artifacts", bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("X-Filename", "Demo.ipa")

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST raw /v1/artifacts: %v", err)
		}
		rawResp, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("status = %d, want 201 (body=%s)", resp.StatusCode, rawResp)
		}
		var art domain.Artifact
		if err := json.Unmarshal(rawResp, &art); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if art.ID == "" || art.Filename != "Demo.ipa" || art.SizeBytes != int64(len(payload)) {
			t.Fatalf("unexpected artifact: %+v", art)
		}
	})

	t.Run("invalid extension rejected with 415", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/artifacts", strings.NewReader("mz"))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Filename", "evil.exe")

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST invalid ext: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnsupportedMediaType {
			t.Fatalf("status = %d, want 415", resp.StatusCode)
		}
	})

	t.Run("missing X-Filename rejected with 400", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/artifacts", strings.NewReader("data"))
		req.Header.Set("Authorization", "Bearer "+token)

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST missing filename: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", resp.StatusCode)
		}
	})

	t.Run("oversized raw upload rejected with 413", func(t *testing.T) {
		oversized := bytes.Repeat([]byte("x"), maxBytes+10)
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/artifacts", bytes.NewReader(oversized))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Filename", "huge.apk")

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST oversized raw: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want 413", resp.StatusCode)
		}
	})

	t.Run("oversized multipart upload rejected with 413", func(t *testing.T) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		part, _ := mw.CreateFormFile("file", "huge.zip")
		_, _ = part.Write(bytes.Repeat([]byte("y"), maxBytes+10))
		_ = mw.Close()

		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/artifacts", &body)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", mw.FormDataContentType())

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST oversized multipart: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want 413", resp.StatusCode)
		}
	})

	t.Run("delete with invalid artifact id returns 400", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/v1/artifacts/not-valid-hex!", nil)
		req.Header.Set("Authorization", "Bearer "+token)

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("DELETE invalid id: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", resp.StatusCode)
		}
	})
}

func TestMCPEndToEndTools(t *testing.T) {
	baseDir := t.TempDir()
	store, err := artifacts.NewStore(baseDir, 4096)
	if err != nil {
		t.Fatalf("NewStore() error: %v", err)
	}
	defer store.Close()

	fakePNG := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x01, 0x02}
	const secretHostPath = "/Users/dev/private/secret-dir/internal-build.apk"

	devMgr := &mockDeviceManager{
		listFn: func(ctx context.Context, platform domain.Platform) ([]domain.Device, error) {
			all := []domain.Device{
				{ID: "emulator-5554", Name: "Pixel_8", Platform: domain.PlatformAndroid, State: domain.StateBooted, OSVersion: "14"},
				{ID: "IOS-UUID-1", Name: "iPhone 16", Platform: domain.PlatformIOS, State: domain.StateShutdown, OSVersion: "18.2"},
			}
			if platform == "" {
				return all, nil
			}
			var filtered []domain.Device
			for _, d := range all {
				if d.Platform == platform {
					filtered = append(filtered, d)
				}
			}
			return filtered, nil
		},
		bootFn: func(ctx context.Context, platform domain.Platform, idOrName string) (domain.BootResult, error) {
			if idOrName == "missing-device" {
				return domain.BootResult{}, fmt.Errorf("%w: device %q not found at %s", domain.ErrNotFound, idOrName, secretHostPath)
			}
			return domain.BootResult{
				Device: domain.Device{
					ID:       "IOS-UUID-1",
					Name:     idOrName,
					Platform: platform,
					State:    domain.StateBooted,
				},
				PreviewURL: "http://mac.ts.net:3400/preview/IOS-UUID-1?token=abc",
				StreamPort: 3400,
			}, nil
		},
		installFn: func(ctx context.Context, platform domain.Platform, deviceID, artifactPath string) error {
			if _, err := os.Stat(artifactPath); err != nil {
				return fmt.Errorf("%w: cannot open %s", domain.ErrNotFound, artifactPath)
			}
			return nil
		},
	}

	uiDriver := &mockUIDriver{
		execFn: func(ctx context.Context, req domain.ActionRequest) (domain.ActionResult, error) {
			if req.Action == domain.ActionScreenshot {
				return domain.ActionResult{
					Output:   "screenshot captured",
					ImagePNG: fakePNG,
					MIMEType: "image/png",
				}, nil
			}
			return domain.ActionResult{Output: fmt.Sprintf("executed %s on %s", req.Action, req.Target)}, nil
		},
	}

	const token = "mcp-test-token"
	srv := httptest.NewServer(NewHandler(Options{
		Version:          "0.1.0",
		Token:            token,
		MaxArtifactBytes: 4096,
		Devices:          devMgr,
		UI:               uiDriver,
		Artifacts:        store,
	}))
	defer srv.Close()

	// Connect with official Go MCP SDK StreamableClientTransport.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	httpClient := &http.Client{
		Transport: &bearerRoundTripper{
			token: token,
			base:  srv.Client().Transport,
		},
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             srv.URL + "/mcp",
		HTTPClient:           httpClient,
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatalf("MCP client.Connect() failed: %v", err)
	}
	defer session.Close()

	if initRes := session.InitializeResult(); initRes == nil || initRes.ServerInfo == nil || initRes.ServerInfo.Name != "gentle-mobile-hub" {
		t.Fatalf("MCP server implementation name = %+v, want %q", initRes, "gentle-mobile-hub")
	}

	t.Run("tools/list exposes all 5 core tools", func(t *testing.T) {
		res, err := session.ListTools(ctx, nil)
		if err != nil {
			t.Fatalf("ListTools() error: %v", err)
		}
		got := make([]string, 0, len(res.Tools))
		for _, tool := range res.Tools {
			got = append(got, tool.Name)
		}
		want := []string{"device_act", "device_boot", "device_install", "device_list", "device_shutdown"}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("tools/list = %v, want %v", got, want)
		}
	})

	t.Run("device_list returns devices and supports platform filter", func(t *testing.T) {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name:      "device_list",
			Arguments: map[string]any{"platform": "android"},
		})
		if err != nil {
			t.Fatalf("device_list error: %v", err)
		}
		if res.IsError {
			t.Fatalf("device_list returned tool error: %+v", res.Content)
		}
		text := firstTextContent(t, res)
		if !strings.Contains(text, "emulator-5554") || strings.Contains(text, "IOS-UUID-1") {
			t.Errorf("device_list filtered output = %s", text)
		}
	})

	t.Run("device_boot returns previewUrl and streamPort", func(t *testing.T) {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "device_boot",
			Arguments: map[string]any{
				"platform": "ios",
				"device":   "iPhone 16",
			},
		})
		if err != nil {
			t.Fatalf("device_boot error: %v", err)
		}
		if res.IsError {
			t.Fatalf("device_boot returned tool error: %+v", res.Content)
		}
		text := firstTextContent(t, res)
		if !strings.Contains(text, "http://mac.ts.net:3400/preview/IOS-UUID-1?token=abc") || !strings.Contains(text, "3400") {
			t.Errorf("device_boot output missing previewUrl/streamPort: %s", text)
		}
	})

	t.Run("device_install installs uploaded artifactId and calls Touch without leaking path", func(t *testing.T) {
		// Upload artifact over HTTP first.
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/artifacts", strings.NewReader("apk-data"))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Filename", "app.apk")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("upload artifact: %v", err)
		}
		var uploaded domain.Artifact
		if err := json.NewDecoder(resp.Body).Decode(&uploaded); err != nil {
			t.Fatalf("decode uploaded artifact: %v", err)
		}
		_ = resp.Body.Close()

		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "device_install",
			Arguments: map[string]any{
				"platform":   "android",
				"deviceId":   "emulator-5554",
				"artifactId": uploaded.ID,
			},
		})
		if err != nil {
			t.Fatalf("device_install error: %v", err)
		}
		if res.IsError {
			t.Fatalf("device_install returned tool error: %+v", res.Content)
		}

		text := firstTextContent(t, res)
		if strings.Contains(text, baseDir) {
			t.Errorf("device_install response leaked local path: %s", text)
		}
		if !slices.Contains(devMgr.Touched(), "emulator-5554") {
			t.Errorf("expected Touch(emulator-5554) to be called, touched=%v", devMgr.Touched())
		}
		devMgr.mu.Lock()
		gotPath := devMgr.installedArg.artifactPath
		devMgr.mu.Unlock()
		if !strings.HasPrefix(gotPath, baseDir) {
			t.Errorf("Install() artifactPath = %q, expected staged path inside %q", gotPath, baseDir)
		}
	})

	t.Run("device_act screenshot returns ImageContent and text content and touches device", func(t *testing.T) {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "device_act",
			Arguments: map[string]any{
				"platform":       "ios",
				"deviceId":       "IOS-UUID-1",
				"action":         "screenshot",
				"timeoutSeconds": 15,
			},
		})
		if err != nil {
			t.Fatalf("device_act screenshot error: %v", err)
		}
		if res.IsError {
			t.Fatalf("device_act screenshot returned tool error: %+v", res.Content)
		}

		var gotText string
		var gotImg *mcp.ImageContent
		for _, c := range res.Content {
			switch v := c.(type) {
			case *mcp.TextContent:
				gotText = v.Text
			case *mcp.ImageContent:
				gotImg = v
			}
		}
		if gotText == "" {
			t.Error("expected TextContent alongside ImageContent")
		}
		if gotImg == nil {
			t.Fatal("expected ImageContent in screenshot result")
		}
		if gotImg.MIMEType != "image/png" {
			t.Errorf("ImageContent.MIMEType = %q, want image/png", gotImg.MIMEType)
		}
		if !bytes.Equal(gotImg.Data, fakePNG) {
			t.Errorf("ImageContent.Data = %x, want %x", gotImg.Data, fakePNG)
		}
		if uiDriver.LastRequest().Timeout != 15*time.Second {
			t.Errorf("Timeout = %v, want 15s", uiDriver.LastRequest().Timeout)
		}
		if !slices.Contains(devMgr.Touched(), "IOS-UUID-1") {
			t.Errorf("expected Touch(IOS-UUID-1), touched=%v", devMgr.Touched())
		}
	})

	t.Run("device_install rejects missing artifactId and artifactPath and supports artifactPath fallback", func(t *testing.T) {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "device_install",
			Arguments: map[string]any{
				"platform": "android",
				"deviceId": "emulator-5554",
			},
		})
		if err != nil {
			t.Fatalf("unexpected protocol error: %v", err)
		}
		if !res.IsError {
			t.Fatal("expected IsError=true when neither artifactId nor artifactPath is provided")
		}

		// Create a local file inside temp dir to exercise artifactPath fallback.
		localAPK := baseDir + "/local-fallback.apk"
		if err := os.WriteFile(localAPK, []byte("apk"), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		res2, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "device_install",
			Arguments: map[string]any{
				"platform":     "android",
				"deviceId":     "emulator-5554",
				"artifactPath": localAPK,
			},
		})
		if err != nil {
			t.Fatalf("device_install fallback error: %v", err)
		}
		if res2.IsError {
			t.Fatalf("device_install fallback returned tool error: %+v", res2.Content)
		}
	})

	t.Run("device_act validates action and forwards fill parameters", func(t *testing.T) {
		badRes, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "device_act",
			Arguments: map[string]any{
				"platform": "android",
				"deviceId": "emulator-5554",
				"action":   "unknown_action",
			},
		})
		if err != nil {
			t.Fatalf("unexpected protocol error: %v", err)
		}
		if !badRes.IsError {
			t.Fatal("expected IsError=true for invalid action")
		}

		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "device_act",
			Arguments: map[string]any{
				"platform":  "android",
				"deviceId":  "emulator-5554",
				"action":    "fill",
				"target":    "email_input",
				"text":      "dev@example.com",
				"packageId": "com.example.app",
			},
		})
		if err != nil {
			t.Fatalf("device_act fill error: %v", err)
		}
		if res.IsError {
			t.Fatalf("device_act fill returned tool error: %+v", res.Content)
		}
		last := uiDriver.LastRequest()
		if last.Action != domain.ActionFill || last.Target != "email_input" || last.Text != "dev@example.com" || last.PackageID != "com.example.app" {
			t.Errorf("unexpected ActionRequest forwarded: %+v", last)
		}
	})

	t.Run("device_shutdown invokes DeviceManager.Shutdown", func(t *testing.T) {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "device_shutdown",
			Arguments: map[string]any{
				"platform": "ios",
				"deviceId": "IOS-UUID-1",
			},
		})
		if err != nil {
			t.Fatalf("device_shutdown error: %v", err)
		}
		if res.IsError {
			t.Fatalf("device_shutdown returned tool error: %+v", res.Content)
		}
		devMgr.mu.Lock()
		gotPlatform := devMgr.shutdownArg.platform
		gotDeviceID := devMgr.shutdownArg.deviceID
		devMgr.mu.Unlock()
		if gotPlatform != domain.PlatformIOS || gotDeviceID != "IOS-UUID-1" {
			t.Errorf("Shutdown called with (%q, %q), want (ios, IOS-UUID-1)", gotPlatform, gotDeviceID)
		}
	})

	t.Run("tool errors are clean and never leak host paths", func(t *testing.T) {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "device_boot",
			Arguments: map[string]any{
				"platform": "ios",
				"device":   "missing-device",
			},
		})
		if err != nil {
			t.Fatalf("unexpected protocol error: %v", err)
		}
		if !res.IsError {
			t.Fatal("expected IsError=true for missing device")
		}
		text := firstTextContent(t, res)
		if strings.Contains(text, secretHostPath) || strings.Contains(text, "/Users/dev") {
			t.Fatalf("tool error leaked host path: %q", text)
		}
		if !strings.Contains(strings.ToLower(text), "not found") {
			t.Errorf("expected clean not-found error message, got %q", text)
		}
	})

	t.Run("raw JSON-RPC POST to /mcp works cleanly in stateless JSON mode", func(t *testing.T) {
		rpcReq := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp", strings.NewReader(rpcReq))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("raw JSON-RPC POST /mcp: %v", err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%s)", resp.StatusCode, raw)
		}
		if !strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
			t.Errorf("Content-Type = %q, want application/json", resp.Header.Get("Content-Type"))
		}
		if !strings.Contains(string(raw), "device_boot") {
			t.Errorf("raw JSON-RPC tools/list body missing device_boot: %s", raw)
		}
	})
}

func firstTextContent(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			return tc.Text
		}
	}
	t.Fatalf("expected TextContent in CallToolResult, got %#v", res.Content)
	return ""
}
