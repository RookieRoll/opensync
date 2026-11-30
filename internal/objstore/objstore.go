// Package objstore is a minimal S3-compatible object store client: SigV4 signing,
// paginated listing and batch deletion with retries. It exists so the release
// tooling can publish to Cloudflare R2 without the aws CLI or an AWS SDK.
package objstore

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	// MaxAttempts bounds retries of one request (network errors, 429 and 5xx).
	MaxAttempts = 4
	// RetryBaseDelay is the first backoff step; it doubles per attempt.
	RetryBaseDelay = 200 * time.Millisecond
	// unsignedPayload lets uploads stream without hashing them twice; R2 accepts
	// it over HTTPS and the aws CLI used the same setting.
	unsignedPayload = "UNSIGNED-PAYLOAD"
	emptyPayload    = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	signRegion      = "auto"
	signService     = "s3"
)

// Client talks to one bucket of an S3-compatible HTTPS endpoint.
type Client struct {
	Endpoint    string
	Bucket      string
	AccessKeyID string
	SecretKey   string
	HTTPClient  *http.Client
	// Sleep is swapped in tests to skip real backoff waits.
	Sleep func(time.Duration)
}

// Object is one listed key.
type Object struct {
	Key          string
	LastModified string
}

type listBucketResult struct {
	IsTruncated           bool   `xml:"IsTruncated"`
	NextContinuationToken string `xml:"NextContinuationToken"`
	Contents              []struct {
		Key          string `xml:"Key"`
		LastModified string `xml:"LastModified"`
	} `xml:"Contents"`
}

// New validates the endpoint and credentials like the frozen script.
func New(endpoint, bucket, accessKeyID, secretKey string) (*Client, error) {
	endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	bucket = strings.Trim(strings.TrimSpace(bucket), "/")
	if !strings.HasPrefix(endpoint, "https://") || bucket == "" {
		return nil, errors.New("R2_ENDPOINT (https://...) and R2_BUCKET are required")
	}
	if accessKeyID == "" || secretKey == "" {
		return nil, errors.New("R2_ACCESS_KEY_ID and R2_SECRET_ACCESS_KEY are required")
	}
	if _, err := url.Parse(endpoint); err != nil {
		return nil, fmt.Errorf("invalid endpoint: %w", err)
	}
	return &Client{
		Endpoint:    endpoint,
		Bucket:      bucket,
		AccessKeyID: accessKeyID,
		SecretKey:   secretKey,
		HTTPClient:  &http.Client{Timeout: 10 * time.Minute},
		Sleep:       time.Sleep,
	}, nil
}

// PutObject uploads one object with the given cache headers.
func (c *Client) PutObject(ctx context.Context, key string, body io.Reader, size int64, cacheControl string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, c.objectURL(key), body)
	if err != nil {
		return err
	}
	request.ContentLength = size
	if cacheControl != "" {
		request.Header.Set("Cache-Control", cacheControl)
	}
	return c.do(request, unsignedPayload)
}

// ListObjects returns every object under prefix, following continuation tokens.
func (c *Client) ListObjects(ctx context.Context, prefix string) ([]Object, error) {
	objects := []Object{}
	token := ""
	for {
		query := url.Values{"list-type": {"2"}, "prefix": {prefix}}
		if token != "" {
			query.Set("continuation-token", token)
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.bucketURL()+"?"+query.Encode(), nil)
		if err != nil {
			return nil, err
		}
		body, err := c.send(request, emptyPayload)
		if err != nil {
			return nil, err
		}
		var listing listBucketResult
		decodeErr := xml.NewDecoder(body).Decode(&listing)
		body.Close()
		if decodeErr != nil {
			return nil, fmt.Errorf("invalid list response: %w", decodeErr)
		}
		for _, item := range listing.Contents {
			objects = append(objects, Object{Key: item.Key, LastModified: item.LastModified})
		}
		if !listing.IsTruncated || listing.NextContinuationToken == "" {
			return objects, nil
		}
		token = listing.NextContinuationToken
	}
}

// DeleteObjects removes the given keys in one batch request.
func (c *Client) DeleteObjects(ctx context.Context, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	var payload bytes.Buffer
	payload.WriteString("<Delete><Quiet>true</Quiet>")
	for _, key := range keys {
		payload.WriteString("<Object><Key>")
		xml.EscapeText(&payload, []byte(key))
		payload.WriteString("</Key></Object>")
	}
	payload.WriteString("</Delete>")
	sum := sha256.Sum256(payload.Bytes())
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.bucketURL()+"?delete=", bytes.NewReader(payload.Bytes()))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/xml")
	return c.do(request, hex.EncodeToString(sum[:]))
}

// DeletePrefix removes every object under prefix.
func (c *Client) DeletePrefix(ctx context.Context, prefix string) error {
	objects, err := c.ListObjects(ctx, prefix)
	if err != nil {
		return err
	}
	for start := 0; start < len(objects); start += 1000 {
		end := min(start+1000, len(objects))
		keys := make([]string, 0, end-start)
		for _, object := range objects[start:end] {
			keys = append(keys, object.Key)
		}
		if err := c.DeleteObjects(ctx, keys); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) objectURL(key string) string { return c.bucketURL() + "/" + escapePath(key) }

func (c *Client) bucketURL() string { return c.Endpoint + "/" + escapePath(c.Bucket) }

func escapePath(value string) string {
	segments := strings.Split(value, "/")
	for index, segment := range segments {
		segments[index] = uriEncode(segment)
	}
	return strings.Join(segments, "/")
}

func uriEncode(value string) string {
	var buffer strings.Builder
	for _, char := range []byte(value) {
		switch {
		case char >= 'A' && char <= 'Z', char >= 'a' && char <= 'z', char >= '0' && char <= '9',
			char == '-', char == '_', char == '.', char == '~':
			buffer.WriteByte(char)
		default:
			fmt.Fprintf(&buffer, "%%%02X", char)
		}
	}
	return buffer.String()
}

func (c *Client) do(request *http.Request, payloadHash string) error {
	body, err := c.send(request, payloadHash)
	if err != nil {
		return err
	}
	return body.Close()
}

// send signs and performs one request, retrying transient failures. Bodies that
// cannot be replayed (an upload stream) fail immediately on a transport error.
func (c *Client) send(request *http.Request, payloadHash string) (io.ReadCloser, error) {
	var lastErr error
	for attempt := 1; attempt <= MaxAttempts; attempt++ {
		if attempt > 1 && c.Sleep != nil {
			c.Sleep(RetryBaseDelay << (attempt - 2))
		}
		current := request.Clone(request.Context())
		c.sign(current, payloadHash, time.Now().UTC())
		response, err := c.HTTPClient.Do(current)
		if err != nil {
			lastErr = err
			if request.Body != nil {
				return nil, err
			}
			continue
		}
		if response.StatusCode >= 200 && response.StatusCode < 300 {
			return response.Body, nil
		}
		detail, _ := io.ReadAll(io.LimitReader(response.Body, 512))
		response.Body.Close()
		lastErr = fmt.Errorf("%s %s: status %d: %s", request.Method, request.URL.Path,
			response.StatusCode, strings.TrimSpace(string(detail)))
		if response.StatusCode != http.StatusTooManyRequests && response.StatusCode < 500 {
			return nil, lastErr
		}
	}
	return nil, fmt.Errorf("after %d attempts: %w", MaxAttempts, lastErr)
}

// sign adds the SigV4 headers. Only header and query canonicalisation is
// needed: uploads use UNSIGNED-PAYLOAD and everything else hashes to empty.
func (c *Client) sign(request *http.Request, payloadHash string, now time.Time) {
	amzDate := now.Format("20060102T150405Z")
	stamp := now.Format("20060102")
	request.Header.Set("X-Amz-Date", amzDate)
	request.Header.Set("X-Amz-Content-Sha256", payloadHash)

	names := make([]string, 0, len(request.Header)+1)
	names = append(names, "host")
	for name := range request.Header {
		lower := strings.ToLower(name)
		if lower != "host" && lower != "authorization" {
			names = append(names, lower)
		}
	}
	sort.Strings(names)
	var canonicalHeaders strings.Builder
	for _, name := range names {
		value := request.Header.Get(name)
		if name == "host" {
			value = request.URL.Host
		}
		fmt.Fprintf(&canonicalHeaders, "%s:%s\n", name, strings.TrimSpace(value))
	}
	signedHeaders := strings.Join(names, ";")

	canonicalRequest := strings.Join([]string{
		request.Method,
		request.URL.EscapedPath(),
		canonicalQueryString(request.URL),
		canonicalHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")

	scope := strings.Join([]string{stamp, signRegion, signService, "aws4_request"}, "/")
	hashedCanonical := sha256.Sum256([]byte(canonicalRequest))
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		hex.EncodeToString(hashedCanonical[:]),
	}, "\n")

	key := hmacSum([]byte("AWS4"+c.SecretKey), stamp)
	key = hmacSum(key, signRegion)
	key = hmacSum(key, signService)
	key = hmacSum(key, "aws4_request")
	request.Header.Set("Authorization", fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		c.AccessKeyID, scope, signedHeaders, hex.EncodeToString(hmacSum(key, stringToSign))))
}

func canonicalQueryString(target *url.URL) string {
	values := target.Query()
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	pairs := make([]string, 0, len(keys))
	for _, key := range keys {
		items := values[key]
		sort.Strings(items)
		for _, item := range items {
			pairs = append(pairs, uriEncode(key)+"="+uriEncode(item))
		}
	}
	return strings.Join(pairs, "&")
}

func hmacSum(key []byte, value string) []byte {
	hash := hmac.New(sha256.New, key)
	hash.Write([]byte(value))
	return hash.Sum(nil)
}
