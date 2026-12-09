package opendevopslambda

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambdacontext"
	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/request"
	"github.com/aws/aws-sdk-go/service/dynamodb"
	"github.com/aws/aws-sdk-go/service/dynamodb/dynamodbiface"
	"github.com/aws/aws-sdk-go/service/s3"
	"github.com/aws/aws-sdk-go/service/s3/s3iface"
	"github.com/google/uuid"
)

type mockS3 struct {
	s3iface.S3API
	input *s3.PutObjectInput
	body  []byte
	err   error
}

func (m *mockS3) PutObjectWithContext(_ aws.Context, input *s3.PutObjectInput, _ ...request.Option) (*s3.PutObjectOutput, error) {
	m.input = input
	var err error
	m.body, err = io.ReadAll(input.Body)
	if err != nil {
		return nil, err
	}
	return &s3.PutObjectOutput{}, m.err
}

type mockDynamoDB struct {
	dynamodbiface.DynamoDBAPI
	input *dynamodb.PutItemInput
	err   error
}

func (m *mockDynamoDB) PutItemWithContext(_ aws.Context, input *dynamodb.PutItemInput, _ ...request.Option) (*dynamodb.PutItemOutput, error) {
	m.input = input
	return &dynamodb.PutItemOutput{}, m.err
}

func lambdaContext() context.Context {
	return lambdacontext.NewContext(context.Background(), &lambdacontext.LambdaContext{
		InvokedFunctionArn: "arn:aws:lambda:us-west-2:123456789000:function:submitImage",
	})
}

func checkResponse(t *testing.T, response events.APIGatewayProxyResponse, err error, status int) string {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected invocation error: %v", err)
	}
	if response.StatusCode != status || response.Headers["Content-Type"] != "application/json" || response.IsBase64Encoded {
		t.Fatalf("unexpected proxy response: %+v", response)
	}
	var body struct {
		ImageID string `json:"ImageId"`
	}
	if err := json.Unmarshal([]byte(response.Body), &body); err != nil {
		t.Fatalf("invalid JSON body: %v", err)
	}
	if status != http.StatusOK && body.ImageID != "error" {
		t.Fatalf("unexpected error body: %s", response.Body)
	}
	return body.ImageID
}

func TestHandlerSuccess(t *testing.T) {
	const imageData = "image bytes"
	const imagePath = "/photo+name.JPG?signature=a+b%2Fc&size=100"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != imagePath {
			t.Errorf("URL changed: %s", r.URL.RequestURI())
		}
		io.WriteString(w, imageData)
	}))
	defer server.Close()
	storage, database := &mockS3{}, &mockDynamoDB{}
	d := Dependency{DepS3: storage, DepDynamoDB: database}
	response, err := d.Handler(lambdaContext(), events.APIGatewayProxyRequest{
		QueryStringParameters: map[string]string{"url": server.URL + imagePath},
	})
	id := checkResponse(t, response, err, http.StatusOK)
	if _, err := uuid.Parse(id); err != nil {
		t.Fatalf("invalid image UUID: %q", id)
	}
	if storage.input == nil || database.input == nil {
		t.Fatal("expected image and metadata writes")
	}
	if aws.StringValue(storage.input.Bucket) != "open-devops-images-us-west-2-123456789000" || aws.StringValue(storage.input.Key) != id || string(storage.body) != imageData {
		t.Fatalf("unexpected stored image: %+v, %q", storage.input, storage.body)
	}
	if aws.StringValue(database.input.TableName) != "ImageLabels" || aws.StringValue(database.input.Item["Id"].S) != id || aws.StringValue(database.input.Item["Label"].S) != "NOT_CLASSIFIED" {
		t.Fatalf("unexpected image metadata: %+v", database.input)
	}
}

func TestURLValidation(t *testing.T) {
	for _, rawURL := range []string{
		"https://example.com/image.jpg", "http://example.com/image.JPEG?token=abc",
		"https://example.com/image.png#fragment", "https://example.com/image.bmp",
		"https://example.com/image.tif", "https://example.com/image.tiff", "https://example.com/image.gif",
	} {
		if !isValidExtension(rawURL) {
			t.Errorf("rejected valid image URL %q", rawURL)
		}
	}
	for _, rawURL := range []string{
		"", "image.jpg", "https:///image.jpg", "ftp://example.com/image.jpg",
		"https://example.com/image.txt", "https://example.com/image?name=.jpg",
		"https://example.com/.jpg/", "https://example.com/%zz.jpg",
		"https://user:password@example.com/image.jpg",
	} {
		t.Run(rawURL, func(t *testing.T) {
			d := Dependency{}
			response, err := d.Handler(context.Background(), events.APIGatewayProxyRequest{
				QueryStringParameters: map[string]string{"url": rawURL},
			})
			checkResponse(t, response, err, http.StatusBadRequest)
		})
	}
}

func TestHandlerInvalidContext(t *testing.T) {
	for _, ctx := range []context.Context{
		context.Background(),
		lambdacontext.NewContext(context.Background(), &lambdacontext.LambdaContext{}),
		lambdacontext.NewContext(context.Background(), &lambdacontext.LambdaContext{InvokedFunctionArn: "bad"}),
		lambdacontext.NewContext(context.Background(), &lambdacontext.LambdaContext{InvokedFunctionArn: "arn:aws:s3:::bucket"}),
	} {
		d := Dependency{}
		response, err := d.Handler(ctx, events.APIGatewayProxyRequest{
			QueryStringParameters: map[string]string{"url": "https://example.com/image.jpg"},
		})
		checkResponse(t, response, err, http.StatusInternalServerError)
	}
}

func TestHandlerFailures(t *testing.T) {
	for _, stage := range []string{"download", "s3", "dynamodb", "cancelled"} {
		t.Run(stage, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if stage == "download" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				io.WriteString(w, "image bytes")
			}))
			defer server.Close()
			storage, database := &mockS3{}, &mockDynamoDB{}
			if stage == "s3" {
				storage.err = errors.New("upload failed")
			}
			if stage == "dynamodb" {
				database.err = errors.New("metadata failed")
			}
			ctx := lambdaContext()
			if stage == "cancelled" {
				cancelled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = cancelled
			}
			d := Dependency{DepS3: storage, DepDynamoDB: database}
			response, err := d.Handler(ctx, events.APIGatewayProxyRequest{
				QueryStringParameters: map[string]string{"url": server.URL + "/image.jpg"},
			})
			checkResponse(t, response, err, http.StatusInternalServerError)
			if (stage == "download" || stage == "cancelled") && storage.input != nil {
				t.Fatal("stored image after failed download")
			}
			if stage != "dynamodb" && database.input != nil {
				t.Fatal("stored metadata after earlier failure")
			}
		})
	}
}
