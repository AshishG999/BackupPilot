package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/s3/manager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

type S3 struct {
	cfg      Config
	client   *s3.Client
	partSize int64
}

func newS3(ctx context.Context, cfg Config, sec Secrets, o Options) (*S3, error) {
	opts := []func(*config.LoadOptions) error{config.WithRegion(cfg.Region)}
	if sec.AccessKeyID != "" {
		opts = append(opts, config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(sec.AccessKeyID, sec.SecretAccessKey, "")))
	}
	// Empty keys -> default chain (IAM role / instance profile / env), useful on AWS.
	awsCfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, err
	}
	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		if cfg.Endpoint != "" {
			ep := cfg.Endpoint
			if !strings.Contains(ep, "://") {
				ep = "https://" + ep
			}
			o.BaseEndpoint = aws.String(ep)
		}
		o.UsePathStyle = cfg.ForcePathStyle
		// Many S3-compatible services (MinIO, R2, B2, Wasabi…) reject the newer default
		// CRC checksums; only send them when an operation requires it.
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	ps := o.S3PartSize
	if ps < 5<<20 {
		ps = 32 << 20
	}
	return &S3{cfg: cfg, client: client, partSize: ps}, nil
}

func (s *S3) key(k string) string { return s.cfg.Prefix + k }

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func (s *S3) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	up := manager.NewUploader(s.client, func(u *manager.Uploader) {
		u.PartSize = s.partSize // 32 MiB * 10,000 parts = 320 GiB max object
		u.Concurrency = 2       // bounded memory: ~partSize*concurrency
		u.LeavePartsOnError = false
	})
	cr := &countingReader{r: r}
	in := &s3.PutObjectInput{
		Bucket:      aws.String(s.cfg.Bucket),
		Key:         aws.String(s.key(key)),
		Body:        cr,
		ContentType: aws.String(contentType(key)),
	}
	if s.cfg.StorageClass != "" && s.cfg.StorageClass != "STANDARD" {
		in.StorageClass = types.StorageClass(s.cfg.StorageClass)
	}
	_, err := up.Upload(ctx, in)
	return cr.n, friendlyS3(err)
}

func (s *S3) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s.cfg.Bucket), Key: aws.String(s.key(key))})
	if err != nil {
		var nsk *types.NoSuchKey
		if errors.As(err, &nsk) {
			return nil, ErrNotFound
		}
		return nil, friendlyS3(err)
	}
	return out.Body, nil
}

func (s *S3) Delete(ctx context.Context, key string) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(s.cfg.Bucket), Key: aws.String(s.key(key))})
	return friendlyS3(err) // S3 DeleteObject is idempotent (missing key = success)
}

func (s *S3) Test(ctx context.Context) *TestResult {
	k := ".backuppilot-test"
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(s.cfg.Bucket), Key: aws.String(s.key(k)), Body: bytes.NewReader([]byte("ok")),
	})
	if err != nil {
		return &TestResult{Error: "write test object failed: " + friendlyS3(err).Error()}
	}
	if _, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(s.cfg.Bucket), Key: aws.String(s.key(k))}); err != nil {
		return &TestResult{Error: "delete test object failed (BackupPilot needs s3:DeleteObject for retention): " + friendlyS3(err).Error()}
	}
	r := &TestResult{OK: true, Message: fmt.Sprintf("read/write access to s3://%s/%s confirmed", s.cfg.Bucket, s.cfg.Prefix)}
	if NeedsRehydration("s3", s.cfg.StorageClass) {
		r.Warnings = append(r.Warnings, s.cfg.StorageClass+" objects cannot be downloaded or restored directly; they must be rehydrated first (hours). Prefer GLACIER_IR for instant restores.")
	}
	return r
}

func (s *S3) StorageClass() string { return s.cfg.StorageClass }

func (s *S3) ruleID() string { return "backuppilot:" + strings.TrimSuffix(s.cfg.Prefix, "/") }

// ApplyLifecycle merges a BackupPilot-owned rule (by ID) into the bucket's
// existing lifecycle configuration. PutBucketLifecycleConfiguration replaces the
// whole configuration, so other rules are read first and preserved.
func (s *S3) ApplyLifecycle(ctx context.Context) (string, error) {
	var rules []types.LifecycleRule
	cur, err := s.client.GetBucketLifecycleConfiguration(ctx, &s3.GetBucketLifecycleConfigurationInput{Bucket: aws.String(s.cfg.Bucket)})
	if err != nil {
		var ae smithy.APIError
		if !(errors.As(err, &ae) && ae.ErrorCode() == "NoSuchLifecycleConfiguration") {
			return "", fmt.Errorf("read lifecycle: %w", friendlyS3(err))
		}
	} else {
		for _, r := range cur.Rules {
			if aws.ToString(r.ID) != s.ruleID() {
				rules = append(rules, r)
			}
		}
	}
	lc := s.cfg.Lifecycle
	if lc.Enabled {
		rule := types.LifecycleRule{
			ID:                             aws.String(s.ruleID()),
			Status:                         types.ExpirationStatusEnabled,
			Filter:                         &types.LifecycleRuleFilter{Prefix: aws.String(s.cfg.Prefix)},
			AbortIncompleteMultipartUpload: &types.AbortIncompleteMultipartUpload{DaysAfterInitiation: aws.Int32(2)},
		}
		for _, t := range lc.Transitions {
			rule.Transitions = append(rule.Transitions, types.Transition{Days: aws.Int32(int32(t.Days)), StorageClass: types.TransitionStorageClass(t.StorageClass)})
		}
		if lc.ExpireDays > 0 {
			rule.Expiration = &types.LifecycleExpiration{Days: aws.Int32(int32(lc.ExpireDays))}
		}
		rules = append(rules, rule)
	}
	if len(rules) == 0 {
		_, err = s.client.DeleteBucketLifecycle(ctx, &s3.DeleteBucketLifecycleInput{Bucket: aws.String(s.cfg.Bucket)})
		if err != nil {
			return "", friendlyS3(err)
		}
		return "lifecycle rule removed", nil
	}
	_, err = s.client.PutBucketLifecycleConfiguration(ctx, &s3.PutBucketLifecycleConfigurationInput{
		Bucket:                 aws.String(s.cfg.Bucket),
		LifecycleConfiguration: &types.BucketLifecycleConfiguration{Rules: rules},
	})
	if err != nil {
		return "", fmt.Errorf("write lifecycle: %w", friendlyS3(err))
	}
	if !lc.Enabled {
		return "lifecycle rule removed (other rules preserved)", nil
	}
	return fmt.Sprintf("lifecycle rule %q applied to prefix %q (%d other rule(s) preserved)", s.ruleID(), s.cfg.Prefix, len(rules)-1), nil
}

func friendlyS3(err error) error {
	if err == nil {
		return nil
	}
	var ae smithy.APIError
	if errors.As(err, &ae) {
		switch ae.ErrorCode() {
		case "InvalidObjectState":
			return errors.New("object is in an archive storage class (GLACIER/DEEP_ARCHIVE) and must be restored (rehydrated) in the AWS console before download")
		case "AccessDenied", "Forbidden":
			return fmt.Errorf("access denied: check the IAM policy for this bucket (%s)", ae.ErrorMessage())
		case "NoSuchBucket":
			return errors.New("bucket does not exist (check bucket name and region)")
		case "InvalidAccessKeyId", "SignatureDoesNotMatch":
			return errors.New("invalid access key or secret key")
		case "PermanentRedirect", "AuthorizationHeaderMalformed":
			return errors.New("wrong region for this bucket")
		case "InvalidStorageClass":
			return errors.New("this storage class is not supported by the provider")
		}
		return fmt.Errorf("%s: %s", ae.ErrorCode(), ae.ErrorMessage())
	}
	return err
}

func contentType(key string) string {
	switch {
	case strings.HasSuffix(key, ".json"):
		return "application/json"
	case strings.HasSuffix(key, ".zst"):
		return "application/zstd"
	case strings.HasSuffix(key, ".gz"):
		return "application/gzip"
	}
	return "application/octet-stream"
}
