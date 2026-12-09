package opendevopslambda

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"submit-image/clustercapacity"
)

type capacityTelemetry struct{}

func (capacityTelemetry) ReadClusters(context.Context) ([]clustercapacity.ClusterTelemetry, error) {
	return []clustercapacity.ClusterTelemetry{
		{ClusterID: "gpu", GPUTotal: 8, GPUUsed: 3},
		{ClusterID: "cpu"},
	}, nil
}

func TestCapacityRoute(t *testing.T) {
	for _, request := range []events.APIGatewayProxyRequest{
		{Path: "/clusters/capacity", HTTPMethod: "GET"},
		{Path: "/Prod/clusters/capacity", Resource: "/clusters/capacity", HTTPMethod: "GET"},
	} {
		d := Dependency{DepTelemetry: capacityTelemetry{}}
		// No image dependencies or Lambda context should be needed by this route.
		response, err := d.Handler(context.Background(), request)
		if err != nil || response.StatusCode != 200 {
			t.Fatalf("response = %+v, error = %v", response, err)
		}
		var report clustercapacity.Report
		if err := json.Unmarshal([]byte(response.Body), &report); err != nil {
			t.Fatal(err)
		}
		if len(report.Clusters) != 2 || report.Clusters[0].GPUUtilizationPercent != 37.5 || report.Clusters[1].GPUUtilizationPercent != 0 {
			t.Fatalf("report = %+v", report)
		}
	}
}
