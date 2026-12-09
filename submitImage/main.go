package main

import (
	"github.com/aws/aws-sdk-go/aws/session"
	"github.com/aws/aws-sdk-go/service/dynamodb"
	"github.com/aws/aws-sdk-go/service/s3"
	"log"
	"net/http"
	"os"
	"submit-image/clustercapacity"
	"submit-image/opendevopslambda"
	"time"

	"github.com/aws/aws-lambda-go/lambda"
)

func init() {
	log.SetOutput(os.Stdout)
}

func main() {
	sess := session.Must(session.NewSession())

	d := opendevopslambda.Dependency{
		DepS3:       s3.New(sess),
		DepDynamoDB: dynamodb.New(sess),
	}

	if endpoint := os.Getenv("CLUSTER_TELEMETRY_URL"); endpoint != "" {
		d.DepTelemetry = &clustercapacity.HTTPTelemetryReader{
			URL:    endpoint,
			Client: &http.Client{Timeout: 3 * time.Second},
		}
	}

	lambda.Start(d.Handler)
}
