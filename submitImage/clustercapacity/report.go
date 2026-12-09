// Package clustercapacity provides cluster capacity reports from telemetry.
package clustercapacity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"

	"github.com/aws/aws-lambda-go/events"
)

// ClusterTelemetry contains resource counts; memory and storage are in bytes.
// Missing GPU counts represent a cluster without GPUs.
type ClusterTelemetry struct {
	ClusterID    string  `json:"cluster_id"`
	ClusterName  string  `json:"cluster_name"`
	CPUTotal     float64 `json:"cpu_total"`
	CPUUsed      float64 `json:"cpu_used"`
	MemoryTotal  int64   `json:"memory_total"`
	MemoryUsed   int64   `json:"memory_used"`
	StorageTotal int64   `json:"storage_total"`
	StorageUsed  int64   `json:"storage_used"`
	GPUTotal     int64   `json:"gpu_total"`
	GPUUsed      int64   `json:"gpu_used"`
}

type ClusterReport struct {
	ClusterTelemetry
	CPUUtilizationPercent     float64 `json:"cpu_utilization_percent"`
	MemoryUtilizationPercent  float64 `json:"memory_utilization_percent"`
	StorageUtilizationPercent float64 `json:"storage_utilization_percent"`
	GPUUtilizationPercent     float64 `json:"gpu_utilization_percent"`
}

type Report struct {
	Clusters []ClusterReport `json:"clusters"`
}

// TelemetryReader allows the data source to be replaced independently of the API.
type TelemetryReader interface {
	ReadClusters(context.Context) ([]ClusterTelemetry, error)
}

func utilization(total, used float64) float64 {
	if total == 0 {
		return 0
	}
	return used / total * 100
}

func validUsage(total, used float64) bool {
	return !math.IsNaN(total) && !math.IsNaN(used) &&
		!math.IsInf(total, 0) && !math.IsInf(used, 0) &&
		total >= 0 && used >= 0 && used <= total
}

func BuildReport(ctx context.Context, reader TelemetryReader) (Report, error) {
	clusters, err := reader.ReadClusters(ctx)
	if err != nil {
		return Report{}, fmt.Errorf("read cluster telemetry: %w", err)
	}
	report := Report{Clusters: make([]ClusterReport, 0, len(clusters))}
	for _, cluster := range clusters {
		if !validUsage(cluster.CPUTotal, cluster.CPUUsed) ||
			cluster.MemoryTotal < 0 || cluster.MemoryUsed < 0 || cluster.MemoryUsed > cluster.MemoryTotal ||
			cluster.StorageTotal < 0 || cluster.StorageUsed < 0 || cluster.StorageUsed > cluster.StorageTotal ||
			cluster.GPUTotal < 0 || cluster.GPUUsed < 0 || cluster.GPUUsed > cluster.GPUTotal {
			return Report{}, fmt.Errorf("invalid resource telemetry for cluster %q", cluster.ClusterID)
		}
		report.Clusters = append(report.Clusters, ClusterReport{
			ClusterTelemetry:          cluster,
			CPUUtilizationPercent:     utilization(cluster.CPUTotal, cluster.CPUUsed),
			MemoryUtilizationPercent:  utilization(float64(cluster.MemoryTotal), float64(cluster.MemoryUsed)),
			StorageUtilizationPercent: utilization(float64(cluster.StorageTotal), float64(cluster.StorageUsed)),
			GPUUtilizationPercent:     utilization(float64(cluster.GPUTotal), float64(cluster.GPUUsed)),
		})
	}
	return report, nil
}

// Handle returns an explicit error for unavailable telemetry, never a false zero report.
func Handle(ctx context.Context, request events.APIGatewayProxyRequest, reader TelemetryReader) (events.APIGatewayProxyResponse, error) {
	respond := func(status int, body string) (events.APIGatewayProxyResponse, error) {
		return events.APIGatewayProxyResponse{
			StatusCode: status,
			Headers:    map[string]string{"Content-Type": "application/json"},
			Body:       body,
		}, nil
	}
	if request.HTTPMethod != http.MethodGet {
		response, err := respond(http.StatusMethodNotAllowed, `{"message":"method not allowed"}`)
		response.Headers["Allow"] = http.MethodGet
		return response, err
	}
	if reader == nil {
		return respond(http.StatusServiceUnavailable, `{"message":"cluster telemetry is not configured"}`)
	}
	report, err := BuildReport(ctx, reader)
	if err != nil {
		return respond(http.StatusBadGateway, `{"message":"cluster telemetry is unavailable or invalid"}`)
	}
	body, err := json.Marshal(report)
	if err != nil {
		return respond(http.StatusInternalServerError, `{"message":"could not encode capacity report"}`)
	}
	return respond(http.StatusOK, string(body))
}

// HTTPTelemetryReader reads {"clusters": [...]} from a configured telemetry service.
// Client should have a timeout shorter than the Lambda timeout.
type HTTPTelemetryReader struct {
	URL    string
	Client *http.Client
}

func (r *HTTPTelemetryReader) ReadClusters(ctx context.Context) ([]ClusterTelemetry, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, r.URL, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	response, err := r.Client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("telemetry returned HTTP %d", response.StatusCode)
	}
	var payload struct {
		Clusters *[]ClusterTelemetry `json:"clusters"`
	}
	decoder := json.NewDecoder(response.Body)
	if err := decoder.Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode telemetry: %w", err)
	}
	if payload.Clusters == nil {
		return nil, errors.New("telemetry must contain a clusters array")
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nil, errors.New("unexpected trailing telemetry data")
	}
	return *payload.Clusters, nil
}
