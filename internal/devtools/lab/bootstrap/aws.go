package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

// awsTimeout bounds each call preflight makes to AWS.
const awsTimeout = 30 * time.Second

// Backend is what preflight reads of the state backend, as the backend
// profile.
type Backend interface {
	// Caller returns the ARN the profile's credentials resolve to.
	Caller(ctx context.Context) (string, error)
	// Bucket returns nil when the state bucket is reachable.
	Bucket(ctx context.Context) error
	// Object reports whether the state bucket holds key.
	Object(ctx context.Context, key string) (bool, error)
}

// AWSOptions configure the Backend NewAWS returns.
type AWSOptions struct {
	// Endpoint, when set, replaces both services' endpoints; S3 is then
	// addressed by path.
	Endpoint string
	// ConfigFiles and CredentialsFiles, when set, replace the shared AWS
	// config and credentials files.
	ConfigFiles, CredentialsFiles []string
}

// NewAWS returns the Backend of s: STS and S3 in s.Region, signed in as
// s.Profile, which takes precedence over credentials in the environment
// as it does for Terraform's backend.
func NewAWS(ctx context.Context, s State, o AWSOptions) (Backend, error) {
	loads := []func(*config.LoadOptions) error{config.WithSharedConfigProfile(s.Profile), config.WithRegion(s.Region)}
	if o.ConfigFiles != nil {
		loads = append(loads, config.WithSharedConfigFiles(o.ConfigFiles))
	}
	if o.CredentialsFiles != nil {
		loads = append(loads, config.WithSharedCredentialsFiles(o.CredentialsFiles))
	}
	cfg, err := config.LoadDefaultConfig(ctx, loads...)
	if err != nil {
		return nil, fmt.Errorf("AWS profile %s: %w", s.Profile, err)
	}
	b := &awsBackend{bucket: s.Bucket}
	b.sts = sts.NewFromConfig(cfg, func(opts *sts.Options) {
		if o.Endpoint != "" {
			opts.BaseEndpoint = aws.String(o.Endpoint)
		}
	})
	b.s3 = s3.NewFromConfig(cfg, func(opts *s3.Options) {
		if o.Endpoint != "" {
			opts.BaseEndpoint = aws.String(o.Endpoint)
			opts.UsePathStyle = true
		}
	})
	return b, nil
}

type awsBackend struct {
	bucket string
	sts    *sts.Client
	s3     *s3.Client
}

func (b *awsBackend) Caller(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, awsTimeout)
	defer cancel()
	out, err := b.sts.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return "", fmt.Errorf("get caller identity: %w", err)
	}
	return aws.ToString(out.Arn), nil
}

func (b *awsBackend) Bucket(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, awsTimeout)
	defer cancel()
	if _, err := b.s3.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(b.bucket)}); err != nil {
		return fmt.Errorf("head bucket %s: %w", b.bucket, err)
	}
	return nil
}

func (b *awsBackend) Object(ctx context.Context, key string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, awsTimeout)
	defer cancel()
	_, err := b.s3.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(b.bucket), Key: aws.String(key)})
	var missing *s3types.NotFound
	if errors.As(err, &missing) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("head object %s: %w", key, err)
	}
	return true, nil
}
