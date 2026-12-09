package opendevopslambda

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambdacontext"
	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/arn"
	"github.com/aws/aws-sdk-go/service/dynamodb"
	"github.com/aws/aws-sdk-go/service/dynamodb/dynamodbiface"
	"github.com/aws/aws-sdk-go/service/s3"
	"github.com/aws/aws-sdk-go/service/s3/s3iface"
	"github.com/google/uuid"
)

type Dependency struct {
	DepS3       s3iface.S3API
	DepDynamoDB dynamodbiface.DynamoDBAPI
}

var bucketRootName = "open-devops-images"

func (d *Dependency) processRequest(ctx context.Context, imageURL, region, accountID string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imageURL, nil)
	if err != nil {
		return "", err
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("image download returned status %d", response.StatusCode)
	}

	data, err := io.ReadAll(response.Body)
	if err != nil {
		return "", err
	}

	bucketName := fmt.Sprintf("%s-%s-%s", bucketRootName, region, accountID)
	imageUUID, err := uuid.NewRandom()
	if err != nil {
		return "", err
	}

	_, err = d.DepS3.PutObjectWithContext(ctx, &s3.PutObjectInput{
		Body:   bytes.NewReader(data),
		Bucket: aws.String(bucketName),
		Key:    aws.String(imageUUID.String()),
	})
	if err != nil {
		return "", err
	}

	_, err = d.DepDynamoDB.PutItemWithContext(ctx, &dynamodb.PutItemInput{
		Item: map[string]*dynamodb.AttributeValue{
			"Id":    {S: aws.String(imageUUID.String())},
			"Label": {S: aws.String("NOT_CLASSIFIED")},
		},
		TableName: aws.String("ImageLabels"),
	})
	if err != nil {
		return "", err
	}

	return imageUUID.String(), nil
}

func isValidExtension(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || parsed.User != nil {
		return false
	}

	switch strings.ToLower(path.Ext(parsed.Path)) {
	case ".jpeg", ".jpg", ".bmp", ".png", ".tiff", ".gif", ".tif":
		return true
	default:
		return false
	}
}

func imageResponse(status int, imageID string) events.APIGatewayProxyResponse {
	// IDs are generated UUIDs or the fixed error marker, never caller input.
	return events.APIGatewayProxyResponse{
		StatusCode: status,
		Headers:    map[string]string{"Content-Type": "application/json"},
		Body:       fmt.Sprintf(`{"ImageId":"%s"}`, imageID),
	}
}

func (d *Dependency) Handler(ctx context.Context, request events.APIGatewayProxyRequest) (events.APIGatewayProxyResponse, error) {
	// API Gateway has already decoded query parameters. Decoding again corrupts
	// signed URLs and paths containing literal plus signs or escaped characters.
	imageURL := request.QueryStringParameters["url"]
	if !isValidExtension(imageURL) {
		return imageResponse(http.StatusBadRequest, "error"), nil
	}

	lc, ok := lambdacontext.FromContext(ctx)
	if !ok || lc == nil {
		log.Print("missing Lambda context")
		return imageResponse(http.StatusInternalServerError, "error"), nil
	}
	functionARN, err := arn.Parse(lc.InvokedFunctionArn)
	if err != nil || functionARN.Service != "lambda" || functionARN.Region == "" || functionARN.AccountID == "" {
		log.Print("invalid invoked function ARN")
		return imageResponse(http.StatusInternalServerError, "error"), nil
	}

	imageID, err := d.processRequest(ctx, imageURL, functionARN.Region, functionARN.AccountID)
	if err != nil {
		// Return a proxy response rather than a Lambda invocation error, which
		// API Gateway would replace with an opaque 502 response.
		log.Printf("image submission failed: %v", err)
		return imageResponse(http.StatusInternalServerError, "error"), nil
	}
	return imageResponse(http.StatusOK, imageID), nil
}
