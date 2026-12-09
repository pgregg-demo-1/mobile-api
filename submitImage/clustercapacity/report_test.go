package clustercapacity

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/aws/aws-lambda-go/events"
)

type stubTelemetry struct {
	clusters []ClusterTelemetry
	err      error
}

func (s stubTelemetry) ReadClusters(context.Context) ([]ClusterTelemetry, error) {
	return s.clusters, s.err
}

func TestReportGPUUsage(t *testing.T) {
	for _, tc := range []struct {
		name        string
		total, used int64
		percent     float64
	}{
		{"GPUs in use", 8, 3, 37.5},
		{"no GPUs", 0, 0, 0},
		{"idle GPUs", 4, 0, 0},
		{"fully utilized GPUs", 4, 4, 100},
		{"fractional percentage", 3, 1, 100.0 / 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cluster := ClusterTelemetry{
				ClusterID: "cluster-1", ClusterName: "AI workloads",
				CPUTotal: 16, CPUUsed: 4, MemoryTotal: 1024, MemoryUsed: 512,
				StorageTotal: 2048, StorageUsed: 512, GPUTotal: tc.total, GPUUsed: tc.used,
			}
			response, err := Handle(context.Background(), events.APIGatewayProxyRequest{HTTPMethod: "GET"}, stubTelemetry{clusters: []ClusterTelemetry{cluster}})
			if err != nil || response.StatusCode != 200 {
				t.Fatalf("response = %+v, error = %v", response, err)
			}
			var report Report
			if err := json.Unmarshal([]byte(response.Body), &report); err != nil {
				t.Fatal(err)
			}
			if len(report.Clusters) != 1 {
				t.Fatalf("clusters = %+v", report.Clusters)
			}
			got := report.Clusters[0]
			if !reflect.DeepEqual(got.ClusterTelemetry, cluster) || math.Abs(got.GPUUtilizationPercent-tc.percent) > 1e-10 {
				t.Fatalf("report = %+v", got)
			}
			if got.CPUUtilizationPercent != 25 || got.MemoryUtilizationPercent != 50 || got.StorageUtilizationPercent != 25 {
				t.Fatalf("non-GPU utilization changed: %+v", got)
			}
			var raw struct {
				Clusters []map[string]interface{} `json:"clusters"`
			}
			if err := json.Unmarshal([]byte(response.Body), &raw); err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"gpu_total", "gpu_used", "gpu_utilization_percent"} {
				if _, ok := raw.Clusters[0][key]; !ok {
					t.Errorf("missing required field %s", key)
				}
			}
		})
	}
}

func TestReportFailures(t *testing.T) {
	failure := errors.New("private upstream failure")
	if _, err := BuildReport(context.Background(), stubTelemetry{err: failure}); !errors.Is(err, failure) {
		t.Fatalf("telemetry error not preserved: %v", err)
	}
	for _, tc := range []struct {
		name   string
		reader TelemetryReader
		method string
		status int
	}{
		{"failed telemetry", stubTelemetry{err: failure}, "GET", 502},
		{"partial telemetry failure", stubTelemetry{clusters: []ClusterTelemetry{{GPUTotal: 8, GPUUsed: 3}}, err: failure}, "GET", 502},
		{"GPU used without capacity", stubTelemetry{clusters: []ClusterTelemetry{{GPUUsed: 1}}}, "GET", 502},
		{"large invalid count", stubTelemetry{clusters: []ClusterTelemetry{{GPUTotal: 1 << 60, GPUUsed: 1<<60 + 1}}}, "GET", 502},
		{"missing configuration", nil, "GET", 503},
		{"unsupported method", nil, "POST", 405},
		{"invalid GPU count", stubTelemetry{clusters: []ClusterTelemetry{{GPUTotal: 1, GPUUsed: 2}}}, "GET", 502},
		{"negative GPU count", stubTelemetry{clusters: []ClusterTelemetry{{GPUTotal: -1}}}, "GET", 502},
		{"invalid CPU telemetry", stubTelemetry{clusters: []ClusterTelemetry{{CPUTotal: math.NaN()}}}, "GET", 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response, err := Handle(context.Background(), events.APIGatewayProxyRequest{HTTPMethod: tc.method}, tc.reader)
			if err != nil || response.StatusCode != tc.status || !json.Valid([]byte(response.Body)) {
				t.Fatalf("response = %+v, error = %v", response, err)
			}
			if response.Headers["Content-Type"] != "application/json" {
				t.Fatal("missing JSON content type")
			}
			if tc.status == 405 && response.Headers["Allow"] != "GET" {
				t.Fatal("missing Allow header")
			}
		})
	}
}

func TestEmptyReport(t *testing.T) {
	response, err := Handle(context.Background(), events.APIGatewayProxyRequest{HTTPMethod: "GET"}, stubTelemetry{})
	if err != nil || response.StatusCode != 200 || response.Body != `{"clusters":[]}` {
		t.Fatalf("response = %+v, error = %v", response, err)
	}
}

func TestHTTPTelemetryReader(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		wantError  bool
	}{
		{"with GPUs", `{"clusters":[{"cluster_id":"gpu","gpu_total":8,"gpu_used":2}]}`, 200, false},
		{"without GPUs", `{"clusters":[{"cluster_id":"cpu"}]}`, 200, false},
		{"empty", `{"clusters":[]}`, 200, false},
		{"upstream failure", `service unavailable`, 503, true},
		{"invalid JSON", `{`, 200, true},
		{"missing clusters", `{}`, 200, true},
		{"null clusters", `{"clusters":null}`, 200, true},
		{"trailing data", `{"clusters":[]} {}`, 200, true},
		{"wrong count type", `{"clusters":[{"gpu_total":"eight"}]}`, 200, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.Header.Get("Accept") != "application/json" {
					t.Error("unexpected telemetry request")
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			reader := &HTTPTelemetryReader{URL: server.URL, Client: server.Client()}
			response, err := Handle(context.Background(), events.APIGatewayProxyRequest{HTTPMethod: "GET"}, reader)
			if err != nil {
				t.Fatal(err)
			}
			wantStatus := 200
			if tc.wantError {
				wantStatus = 502
			}
			if response.StatusCode != wantStatus {
				t.Fatalf("response = %+v", response)
			}
		})
	}
}

func TestTelemetryCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	reader := &HTTPTelemetryReader{URL: "http://localhost", Client: http.DefaultClient}
	if _, err := reader.ReadClusters(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}
