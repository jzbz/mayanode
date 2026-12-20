package mayaclient

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/go-retryablehttp"
	"github.com/prometheus/client_golang/prometheus"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
	openapi "gitlab.com/mayachain/mayanode/openapi/gen"
)

func historicalTestBridge(host string) *mayachainBridge {
	httpClient := retryablehttp.NewClient()
	httpClient.RetryMax = 0
	httpClient.Logger = nil
	return &mayachainBridge{
		cfg:        config.BifrostClientConfiguration{ChainHost: host},
		httpClient: httpClient,
		errCounter: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "historical_height_errors_total", Help: "Historical height query errors in tests."}, []string{"reason", "detail"}),
	}
}

func TestHistoricalLastObservedHeightValidation(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		wantError  bool
	}{
		{"valid", `[{"chain":"ZEC","mayachain":1237,"last_observed_in":3500000}]`, http.StatusOK, false},
		{"ignored height", `[{"chain":"ZEC","mayachain":1238,"last_observed_in":3500010}]`, http.StatusOK, true},
		{"missing chain", `[{"chain":"BTC","mayachain":1237,"last_observed_in":3500000}]`, http.StatusOK, true},
		{"empty", `[]`, http.StatusOK, true},
		{"zero observed", `[{"chain":"ZEC","mayachain":1237,"last_observed_in":0}]`, http.StatusOK, true},
		{"negative observed", `[{"chain":"ZEC","mayachain":1237,"last_observed_in":-1}]`, http.StatusOK, true},
		{"bad json", `{`, http.StatusOK, true},
		{"pruned", `height pruned`, http.StatusNotFound, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != LastBlockEndpoint+"/ZEC" || r.URL.Query().Get("height") != "1237" {
					t.Errorf("unexpected historical request: %s", r.URL)
				}
				// Latest-state header must not override historical body identity.
				w.Header().Set("X-Mayachain-Height", "9999")
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			for _, host := range []string{server.URL, strings.TrimPrefix(server.URL, "http://")} {
				bridge := historicalTestBridge(host)
				got, err := bridge.GetLastObservedInHeightAtHeight(common.ZECChain, 1237)
				if (err != nil) != tc.wantError || (!tc.wantError && got != 3500000) {
					t.Fatalf("height=%d err=%v, wantError=%v", got, err, tc.wantError)
				}
			}
		})
	}
	bridge := historicalTestBridge("unused.invalid")
	for _, height := range []int64{0, -1} {
		if _, err := bridge.GetLastObservedInHeightAtHeight(common.ZECChain, height); err == nil {
			t.Fatalf("accepted height %d", height)
		}
	}
	if _, err := bridge.GetLastObservedInHeightAtHeight(common.EmptyChain, 1); err == nil {
		t.Fatal("accepted empty chain")
	}
}

func TestHistoricalLastObservedHeightConcurrentUncached(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		height := int64(9999)
		if value := r.URL.Query().Get("height"); value != "" {
			var err error
			height, err = strconv.ParseInt(value, 10, 64)
			if err != nil {
				t.Error(err)
			}
		}
		_ = json.NewEncoder(w).Encode([]openapi.LastBlock{{Chain: "ZEC", Mayachain: height, LastObservedIn: height + 100}})
	}))
	defer server.Close()
	bridge := historicalTestBridge(server.URL)
	const requests = 32
	var wg sync.WaitGroup
	for index := 0; index < requests; index++ {
		wg.Add(1)
		go func(height int64) {
			defer wg.Done()
			// Repeated heights are also uncached; no historical URL is retained.
			for retry := 0; retry < 2; retry++ {
				got, err := bridge.GetLastObservedInHeightAtHeight(common.ZECChain, height)
				if err != nil || got != height+100 {
					t.Errorf("height %d: got %d, err %v", height, got, err)
				}
			}
		}(int64(index + 1))
	}
	// Latest queries share the ordinary cache while historical queries bypass it.
	got, err := bridge.GetLastObservedInHeight(common.ZECChain)
	if err != nil || got != 10099 {
		t.Fatalf("latest: got %d, err %v", got, err)
	}
	wg.Wait()
	if calls.Load() != requests*2+1 {
		t.Errorf("request count %d", calls.Load())
	}
	httpResponseCachesMu.Lock()
	defer httpResponseCachesMu.Unlock()
	for key := range httpResponseCaches {
		if strings.Contains(key, strings.TrimPrefix(server.URL, "http://")) && strings.Contains(key, "height=") {
			t.Errorf("historical response retained in shared cache: %s", key)
		}
	}
}

func TestHistoricalMayachainVersionActivation(t *testing.T) {
	for _, latest := range []string{"1.132.4", "1.135.0"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			version := latest
			if height := r.URL.Query().Get("height"); height != "" {
				w.Header().Set("X-Mayachain-Query-Height", height)
				version = "1.132.4"
				if height == "1238" {
					version = "1.135.0"
				}
			}
			w.Header().Set("X-Mayachain-Height", "9999")
			_ = json.NewEncoder(w).Encode(openapi.VersionResponse{Current: version})
		}))
		bridge := historicalTestBridge(server.URL)
		// Populate two different latest-version caches; the same outbound's
		// historical version must agree before and after the activation boundary.
		current, err := bridge.GetMayachainVersion()
		if err != nil || current.String() != latest {
			t.Fatalf("latest version %s, err %v", current, err)
		}
		for _, tc := range []struct {
			height int64
			want   string
		}{{1237, "1.132.4"}, {1238, "1.135.0"}} {
			version, err := bridge.GetMayachainVersionAtHeight(tc.height)
			if err != nil || version.String() != tc.want {
				t.Fatalf("latest=%s height=%d: version=%s err=%v", latest, tc.height, version, err)
			}
		}
		server.Close()
		httpResponseCachesMu.Lock()
		for key := range httpResponseCaches {
			if strings.Contains(key, strings.TrimPrefix(server.URL, "http://")) && strings.Contains(key, "height=") {
				t.Errorf("historical version retained in cache: %s", key)
			}
		}
		httpResponseCachesMu.Unlock()
	}
}

func TestHistoricalMayachainVersionRejectsAmbiguousState(t *testing.T) {
	for _, tc := range []struct {
		name, header, body string
		status             int
	}{
		{"missing proof", "", `{"current":"1.135.0"}`, http.StatusOK},
		{"latest proof", "1238", `{"current":"1.135.0"}`, http.StatusOK},
		{"malformed proof", "unknown", `{"current":"1.135.0"}`, http.StatusOK},
		{"missing current version", "1237", `{}`, http.StatusOK},
		{"invalid version", "1237", `{"current":"not-semver"}`, http.StatusOK},
		{"malformed body", "1237", `{`, http.StatusOK},
		{"pruned", "1237", `height pruned`, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != ChainVersionEndpoint || r.URL.Query().Get("height") != "1237" {
					t.Errorf("invalid version query %s", r.URL)
				}
				w.Header().Set("X-Mayachain-Query-Height", tc.header)
				w.Header().Set("X-Mayachain-Height", "1237")
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			if _, err := historicalTestBridge(server.URL).GetMayachainVersionAtHeight(1237); err == nil {
				t.Fatal("accepted unverified historical version")
			}
		})
	}
	for _, height := range []int64{0, -1} {
		if _, err := historicalTestBridge("unused.invalid").GetMayachainVersionAtHeight(height); err == nil {
			t.Fatalf("accepted invalid version height %d", height)
		}
	}
}

func TestHistoricalMimirAtHeight(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != MimirEndpoint+"/key/SOLAnchorMarginSeconds" {
			t.Errorf("unexpected mimir query %s", r.URL)
		}
		height := r.URL.Query().Get("height")
		w.Header().Set("X-Mayachain-Query-Height", height)
		w.Header().Set("X-Mayachain-Height", "9999")
		switch height {
		case "1237":
			_, _ = fmt.Fprint(w, "10")
		case "1238":
			_, _ = fmt.Fprint(w, "-1")
		default:
			t.Errorf("unexpected height %q", height)
		}
	}))
	defer server.Close()
	for _, host := range []string{server.URL, strings.TrimPrefix(server.URL, "http://")} {
		bridge := historicalTestBridge(host)
		for retry := 0; retry < 2; retry++ {
			v, err := bridge.GetMimirAtHeight("SOLAnchorMarginSeconds", 1237)
			if err != nil || v != 10 {
				t.Fatalf("height 1237: got %d, err %v", v, err)
			}
			v, err = bridge.GetMimirAtHeight("SOLAnchorMarginSeconds", 1238)
			if err != nil || v != -1 {
				t.Fatalf("height 1238 (unset): got %d, err %v", v, err)
			}
		}
	}
	// Uncached: every read reaches the server.
	if calls.Load() != 8 {
		t.Errorf("request count %d", calls.Load())
	}
}

func TestHistoricalMimirAtHeightRejectsAmbiguousState(t *testing.T) {
	for _, tc := range []struct {
		name, header, body string
		status             int
	}{
		{"missing proof", "", `10`, http.StatusOK},
		{"latest proof", "9999", `10`, http.StatusOK},
		{"older proof", "1236", `10`, http.StatusOK},
		{"malformed proof", "unknown", `10`, http.StatusOK},
		{"null value", "1237", `null`, http.StatusOK},
		{"malformed body", "1237", `{`, http.StatusOK},
		{"string body", "1237", `"10"`, http.StatusOK},
		{"pruned", "1237", `height pruned`, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != MimirEndpoint+"/key/SOLAnchorMarginSeconds" || r.URL.Query().Get("height") != "1237" {
					t.Errorf("invalid mimir query %s", r.URL)
				}
				if tc.header != "" {
					w.Header().Set("X-Mayachain-Query-Height", tc.header)
				}
				w.Header().Set("X-Mayachain-Height", "1237")
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			if v, err := historicalTestBridge(server.URL).GetMimirAtHeight("SOLAnchorMarginSeconds", 1237); err == nil {
				t.Fatalf("accepted unverified historical mimir %d", v)
			}
		})
	}
	for _, height := range []int64{0, -1} {
		if _, err := historicalTestBridge("unused.invalid").GetMimirAtHeight("SOLAnchorMarginSeconds", height); err == nil {
			t.Fatalf("accepted invalid mimir height %d", height)
		}
	}
	if _, err := historicalTestBridge("unused.invalid").GetMimirAtHeight("", 1237); err == nil {
		t.Fatal("accepted empty mimir key")
	}
}

func TestHistoricalMimirAdminLockAtHeight(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != MimirEndpoint+"/admin_lock/ZECSaplingOutputsDisabled" {
			t.Errorf("unexpected mimir admin lock query %s", r.URL)
		}
		height := r.URL.Query().Get("height")
		w.Header().Set("X-Mayachain-Query-Height", height)
		w.Header().Set("X-Mayachain-Height", "9999")
		switch height {
		case "1237":
			_, _ = fmt.Fprint(w, "true")
		case "1238":
			_, _ = fmt.Fprint(w, "false")
		default:
			t.Errorf("unexpected height %q", height)
		}
	}))
	defer server.Close()
	bridge := historicalTestBridge(server.URL)
	if locked, err := bridge.GetAdminMimirLockAtHeight("ZECSaplingOutputsDisabled", 1237); err != nil || !locked {
		t.Fatalf("height 1237: got %v, err %v", locked, err)
	}
	if locked, err := bridge.GetAdminMimirLockAtHeight("ZECSaplingOutputsDisabled", 1238); err != nil || locked {
		t.Fatalf("height 1238: got %v, err %v", locked, err)
	}
}

func TestHistoricalMimirAdminLockAtHeightRejectsAmbiguousState(t *testing.T) {
	for _, tc := range []struct {
		name, header, body string
		status             int
	}{
		{"missing proof", "", `true`, http.StatusOK},
		{"latest proof", "9999", `true`, http.StatusOK},
		{"null value", "1237", `null`, http.StatusOK},
		{"malformed body", "1237", `{`, http.StatusOK},
		{"string body", "1237", `"true"`, http.StatusOK},
		{"pruned", "1237", `height pruned`, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.header != "" {
					w.Header().Set("X-Mayachain-Query-Height", tc.header)
				}
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			if locked, err := historicalTestBridge(server.URL).GetAdminMimirLockAtHeight("ZECSaplingOutputsDisabled", 1237); err == nil {
				t.Fatalf("accepted unverified historical mimir admin lock %v", locked)
			}
		})
	}
	for _, height := range []int64{0, -1} {
		if _, err := historicalTestBridge("unused.invalid").GetAdminMimirLockAtHeight("ZECSaplingOutputsDisabled", height); err == nil {
			t.Fatalf("accepted invalid mimir admin lock height %d", height)
		}
	}
}
