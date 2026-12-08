package archive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/boond-dev/server/internal/platform"
	"golang.org/x/net/html"
)

var (
	ErrInvalidOrigin = errors.New("invalid origin")
	ErrTooLarge      = errors.New("archive too large")
	ErrTimeout       = errors.New("archive timeout")
)

type Options struct {
	MaxBytes int64
	Timeout  time.Duration
}

// Fetch retrieves a remote resource with the same public-host/SSRF checks used
// by archive capture. It is used for favicon and renderer inputs.
func Fetch(ctx context.Context, raw string, maxBytes int64, timeout time.Duration) ([]byte, string, error) {
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	norm, err := platform.NormalizeURL(raw)
	if err != nil {
		return nil, "", ErrInvalidOrigin
	}
	u, err := url.Parse(norm.Link)
	if err != nil || u == nil {
		return nil, "", ErrInvalidOrigin
	}
	if !publicHost(u.Hostname()) {
		return nil, "", ErrInvalidOrigin
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	dialer := &net.Dialer{Timeout: 5 * time.Second, Control: func(network, address string, conn syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip := net.ParseIP(host)
		if ip == nil || !publicIP(ip) {
			return ErrInvalidOrigin
		}
		return nil
	}}
	client := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return dialer.DialContext(ctx, network, addr)
			},
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: timeout,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 || !publicHost(req.URL.Hostname()) {
				return ErrInvalidOrigin
			}
			return nil
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, norm.Link, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "Boond/0.1 (+https://github.com/boond-dev/server)")
	req.Header.Set("Accept", "image/*,text/html;q=0.8,*/*;q=0.5")
	res, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 {
		return nil, "", fmt.Errorf("fetch status %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(body)) > maxBytes {
		return nil, "", ErrTooLarge
	}
	return body, res.Header.Get("Content-Type"), nil
}

func Capture(ctx context.Context, raw string, opts Options) ([]byte, error) {
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = 70 << 20
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 20 * time.Second
	}
	norm, err := platform.NormalizeURL(raw)
	if err != nil {
		return nil, ErrInvalidOrigin
	}
	u, err := url.Parse(norm.Link)
	if err != nil || u == nil {
		return nil, ErrInvalidOrigin
	}
	if !publicHost(u.Hostname()) {
		return nil, ErrInvalidOrigin
	}
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()
	dialer := &net.Dialer{Timeout: 5 * time.Second, Control: func(network, address string, conn syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip := net.ParseIP(host)
		if ip == nil || !publicIP(ip) {
			return ErrInvalidOrigin
		}
		return nil
	}}
	client := &http.Client{
		Timeout: opts.Timeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return dialer.DialContext(ctx, network, addr)
			},
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 10 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return ErrInvalidOrigin
			}
			if !publicHost(req.URL.Hostname()) {
				return ErrInvalidOrigin
			}
			return nil
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, norm.Link, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Boond/0.1 (+https://github.com/boond-dev/server)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	res, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, ErrTimeout
		}
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 {
		return nil, fmt.Errorf("archive status %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, opts.MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > opts.MaxBytes {
		return nil, ErrTooLarge
	}
	return SanitizeHTML(norm.Link, body)
}

func publicHost(host string) bool {
	if host == "" {
		return false
	}
	ips, err := net.LookupIP(host)
	if err != nil || len(ips) == 0 {
		return false
	}
	for _, ip := range ips {
		if !publicIP(ip) {
			return false
		}
	}
	return true
}

func publicIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	denied := []string{
		"0.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
		"172.16.0.0/12", "192.0.0.0/24", "192.168.0.0/16", "198.18.0.0/15",
		"224.0.0.0/4", "240.0.0.0/4", "::1/128", "fc00::/7", "fe80::/10",
		"ff00::/8", "2001:db8::/32", "64:ff9b::/96", "2002::/16",
	}
	for _, raw := range denied {
		_, network, _ := net.ParseCIDR(raw)
		if network != nil && network.Contains(ip) {
			return false
		}
	}
	return true
}

// ValidatePublicURL normalizes and checks a URL before an outbound request.
func ValidatePublicURL(raw string) (string, error) {
	norm, err := platform.NormalizeURL(raw)
	if err != nil {
		return "", ErrInvalidOrigin
	}
	u, _ := url.Parse(norm.Link)
	if u == nil || !publicHost(u.Hostname()) {
		return "", ErrInvalidOrigin
	}
	return norm.Link, nil
}

// SanitizeHTML removes active content, strips inline event handlers and
// javascript: URLs, and absolutizes relative resource URLs.
func SanitizeHTML(baseURL string, data []byte) ([]byte, error) {
	base, _ := url.Parse(baseURL)
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch strings.ToLower(n.Data) {
			case "script", "style", "iframe", "frame", "frameset", "object", "embed",
				"applet", "form", "input", "button", "textarea", "select", "link", "meta",
				"base", "svg", "math", "template":
				removeNode(n)
				return
			}
			attrs := n.Attr[:0]
			for _, a := range n.Attr {
				key := strings.ToLower(a.Key)
				if strings.HasPrefix(key, "on") || key == "style" || key == "srcdoc" ||
					key == "formaction" || key == "xlink:href" {
					continue
				}
				val := a.Val
				switch key {
				case "href", "src", "action", "poster", "data":
					cleaned, ok := safeArchiveURL(base, val)
					if !ok {
						continue
					}
					val = cleaned
				}
				a.Val = val
				attrs = append(attrs, a)
			}
			n.Attr = attrs
		}
		for c := n.FirstChild; c != nil; {
			next := c.NextSibling
			walk(c)
			c = next
		}
	}
	walk(doc)
	var out bytes.Buffer
	if err := html.Render(&out, doc); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func safeArchiveURL(base *url.URL, raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", true
	}
	// Browsers ignore C0 controls and whitespace while parsing a scheme. Reject
	// any value that still contains them before resolving.
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	ref, err := url.Parse(trimmed)
	if err != nil {
		return "", false
	}
	lowerScheme := strings.ToLower(ref.Scheme)
	if ref.Scheme != "" && lowerScheme != "http" && lowerScheme != "https" &&
		lowerScheme != "mailto" && lowerScheme != "tel" {
		return "", false
	}
	if base != nil {
		ref = base.ResolveReference(ref)
	}
	if ref.Scheme != "" && strings.ToLower(ref.Scheme) != "http" &&
		strings.ToLower(ref.Scheme) != "https" && strings.ToLower(ref.Scheme) != "mailto" &&
		strings.ToLower(ref.Scheme) != "tel" {
		return "", false
	}
	return ref.String(), true
}

func removeNode(n *html.Node) {
	if n.Parent != nil {
		n.Parent.RemoveChild(n)
	}
}
