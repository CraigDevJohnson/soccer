package lastknown

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

const (
	// key is where the archive worker writes the file, and the one object the
	// function's role may read (infra/lambda.tf).
	key = "control/last-known-games.json"
	// maxBytes is the most the worker writes (json_limit in hosted_storage.py).
	maxBytes = 1 << 20
)

// FromS3 reads the file from the archive's bucket with the credentials Lambda
// puts in the environment. AWS_ENDPOINT_URL_S3, the AWS SDKs' own setting,
// points it at a stand-in.
func FromS3(bucket string) *Games {
	options := s3.Options{
		Region: os.Getenv("AWS_REGION"),
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{
				AccessKeyID:     os.Getenv("AWS_ACCESS_KEY_ID"),
				SecretAccessKey: os.Getenv("AWS_SECRET_ACCESS_KEY"),
				SessionToken:    os.Getenv("AWS_SESSION_TOKEN"),
			}, nil
		}),
	}
	if endpoint := os.Getenv("AWS_ENDPOINT_URL_S3"); endpoint != "" {
		options.BaseEndpoint = aws.String(endpoint)
		options.UsePathStyle = true
	}
	client := s3.New(options)
	return &Games{Read: func(ctx context.Context) ([]byte, error) {
		out, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
		if err != nil {
			return nil, err
		}
		defer out.Body.Close()
		body, err := io.ReadAll(io.LimitReader(out.Body, maxBytes+1))
		if err != nil {
			return nil, err
		}
		if len(body) > maxBytes {
			return nil, fmt.Errorf("%s is larger than %d bytes", key, maxBytes)
		}
		return body, nil
	}}
}
