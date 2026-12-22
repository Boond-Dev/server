package s3backup

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"
)

type Client struct {
	Endpoint     string
	Region       string
	Bucket       string
	Prefix       string
	AccessKey    string
	SecretKey    string
	PathStyle    bool
	SSE          string
	AllowPrivate bool
	HTTP         *http.Client
}

func New(endpoint, region, bucket, prefix, accessKey, secretKey string, pathStyle bool, sse string) *Client {
	return NewWithPolicy(endpoint, region, bucket, prefix, accessKey, secretKey, pathStyle, sse, true)
}

// NewWithPolicy builds a client. Set allowPrivate only for operator-configured
// destinations; user-configured endpoints must stay on public addresses unless
// the operator explicitly opts in.
func NewWithPolicy(endpoint, region, bucket, prefix, accessKey, secretKey string, pathStyle bool, sse string, allowPrivate bool) *Client {
	if region == "" {
		region = "us-east-1"
	}
	if endpoint == "" {
		endpoint = "https://s3." + region + ".amazonaws.com"
	}
	c := &Client{
		Endpoint: strings.TrimRight(endpoint, "/"), Region: region, Bucket: bucket,
		Prefix: strings.Trim(prefix, "/"), AccessKey: accessKey, SecretKey: secretKey,
		PathStyle: pathStyle, SSE: sse, AllowPrivate: allowPrivate,
	}
	transport := &http.Transport{
		Proxy:                 nil,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 2 * time.Minute,
	}
	if !allowPrivate {
		dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
		transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			for _, ip := range ips {
				if !publicIP(ip) {
					return nil, errors.New("s3 endpoint resolves to a private address")
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
		}
	}
	c.HTTP = &http.Client{Timeout: 2 * time.Minute, Transport: transport}
	return c
}

func publicIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	for _, raw := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "169.254.0.0/16", "192.0.0.0/24",
		"198.18.0.0/15", "240.0.0.0/4", "fc00::/7", "fe80::/10", "ff00::/8",
		// IPv4-embedded and NAT64 forms reach the v4 address space through a v6
		// literal; archive.go already rejects them.
		"64:ff9b::/96", "64:ff9b:1::/48", "2002::/16",
	} {
		_, network, _ := net.ParseCIDR(raw)
		if network != nil && network.Contains(ip) {
			return false
		}
	}
	return true
}

// Test verifies write and delete permission without retaining an object.
func (c *Client) Test(ctx context.Context) error {
	key := path.Join(c.Prefix, ".boond-connection-test-"+rand.Text())
	req, err := c.request(ctx, http.MethodPut, key, []byte("boond test"), "text/plain")
	if err != nil {
		return err
	}
	req.Header.Set("If-None-Match", "*")
	if err := c.do(req); err != nil {
		return err
	}
	return c.delete(ctx, key)
}

func (c *Client) UploadBackup(ctx context.Context, userID int64, backupID string, data []byte) error {
	key := c.backupKey(userID, backupID)
	return c.put(ctx, key, data, "application/zip")
}

func (c *Client) DeleteBackup(ctx context.Context, userID int64, backupID string) error {
	return c.delete(ctx, c.backupKey(userID, backupID))
}

func (c *Client) DownloadBackup(ctx context.Context, userID int64, backupID string) ([]byte, error) {
	req, err := c.request(ctx, http.MethodGet, c.backupKey(userID, backupID), nil, "")
	if err != nil {
		return nil, err
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 16<<10))
		return nil, fmt.Errorf("s3 %s: %s", res.Status, strings.TrimSpace(string(msg)))
	}
	// Read one byte past the cap so an oversized object is reported instead of
	// being silently truncated into a corrupt ZIP.
	const maxBackupBytes = 1 << 30
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBackupBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxBackupBytes {
		return nil, fmt.Errorf("backup in s3 exceeds the %d byte download limit", maxBackupBytes)
	}
	return body, nil
}

// Location identifies the exact object without retaining credentials.
func (c *Client) Location(userID int64, backupID string) string {
	return fmt.Sprintf("%q/%t/%q/%q", c.Endpoint, c.PathStyle, c.Bucket, c.backupKey(userID, backupID))
}

func (c *Client) backupKey(userID int64, backupID string) string {
	parts := []string{fmt.Sprintf("%d", userID), backupID, "backup.zip"}
	if c.Prefix != "" {
		parts = append([]string{c.Prefix}, parts...)
	}
	return path.Join(parts...)
}

func (c *Client) put(ctx context.Context, key string, data []byte, contentType string) error {
	req, err := c.request(ctx, http.MethodPut, key, data, contentType)
	if err != nil {
		return err
	}
	return c.do(req)
}

func (c *Client) delete(ctx context.Context, key string) error {
	req, err := c.request(ctx, http.MethodDelete, key, nil, "")
	if err != nil {
		return err
	}
	return c.do(req)
}

func (c *Client) request(ctx context.Context, method, key string, body []byte, contentType string) (*http.Request, error) {
	if c.Bucket == "" || c.AccessKey == "" || c.SecretKey == "" {
		return nil, errors.New("s3 is not configured")
	}
	base, err := url.Parse(c.Endpoint)
	if err != nil {
		return nil, err
	}
	if c.PathStyle {
		base.Path = path.Join(base.Path, c.Bucket, key)
	} else {
		base.Host = c.Bucket + "." + base.Host
		base.Path = path.Join(base.Path, key)
	}
	// Keep slashes in object keys; url.URL.EscapedPath handles encoding.
	req, err := http.NewRequestWithContext(ctx, method, base.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return sign(req, c.AccessKey, c.SecretKey, c.Region, time.Now().UTC(), body, c.SSE), nil
}

func (c *Client) do(req *http.Request) error {
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		_, _ = io.Copy(io.Discard, res.Body)
		return nil
	}
	msg, _ := io.ReadAll(io.LimitReader(res.Body, 16<<10))
	return fmt.Errorf("s3 %s: %s", res.Status, strings.TrimSpace(string(msg)))
}

func sign(req *http.Request, accessKey, secretKey, region string, now time.Time, body []byte, sse string) *http.Request {
	payloadHash := sha256Hex(body)
	amzDate := now.Format("20060102T150405Z")
	date := now.Format("20060102")
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	if sse != "" {
		req.Header.Set("x-amz-server-side-encryption", sse)
	}

	headers := map[string]string{
		"host":                 req.URL.Host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if sse != "" {
		headers["x-amz-server-side-encryption"] = sse
	}
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var canonicalHeaders strings.Builder
	for _, k := range keys {
		canonicalHeaders.WriteString(k + ":" + strings.TrimSpace(headers[k]) + "\n")
	}
	signedHeaders := strings.Join(keys, ";")

	canonicalRequest := strings.Join([]string{
		req.Method,
		canonicalURI(req.URL),
		canonicalQuery(req.URL),
		canonicalHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")
	scope := date + "/" + region + "/s3/aws4_request"
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))

	kDate := hmacSHA256([]byte("AWS4"+secretKey), date)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+accessKey+"/"+scope+
		", SignedHeaders="+signedHeaders+", Signature="+signature)
	return req
}

// canonicalURI builds the SigV4 canonical URI. url.URL.EscapedPath() leaves
// sub-delimiters such as $&()=: unescaped, which AWS re-encodes, so any key
// containing one produced SignatureDoesNotMatch on every request. SigV4 requires
// everything except unreserved characters and "/" to be percent-encoded.
func canonicalURI(u *url.URL) string {
	escaped := u.EscapedPath()
	if escaped == "" {
		return "/"
	}
	segments := strings.Split(escaped, "/")
	for i, segment := range segments {
		raw, err := url.PathUnescape(segment)
		if err != nil {
			raw = segment
		}
		segments[i] = sigV4Escape(raw)
	}
	return strings.Join(segments, "/")
}

func sigV4Escape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}
	return b.String()
}

func canonicalQuery(u *url.URL) string {
	values := u.Query()
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vals := values[k]
		sort.Strings(vals)
		for _, v := range vals {
			parts = append(parts, awsEscape(k)+"="+awsEscape(v))
		}
	}
	return strings.Join(parts, "&")
}

func awsEscape(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	_, _ = h.Write([]byte(data))
	return h.Sum(nil)
}
