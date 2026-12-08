package platform

import (
	"fmt"
	"net"
	"net/url"
	"sort"
	"strings"
)

type NormalizedURL struct {
	Link         string
	Domain       string
	DuplicateKey string
}

var trackingParams = map[string]bool{
	"ref": true, "ref_src": true, "source": true, "fbclid": true, "gclid": true,
	"mc_cid": true, "mc_eid": true, "igshid": true, "yclid": true,
	"_hsenc": true, "_hsmi": true, "mkt_tok": true,
}

func NormalizeURL(raw string) (NormalizedURL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return NormalizedURL{}, fmt.Errorf("link is required")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return NormalizedURL{}, fmt.Errorf("invalid url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return NormalizedURL{}, fmt.Errorf("unsupported scheme")
	}
	if u.Host == "" {
		return NormalizedURL{}, fmt.Errorf("missing host")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	host = strings.TrimSuffix(host, ".")
	if strings.HasPrefix(host, "www.") {
		host = strings.TrimPrefix(host, "www.")
	}
	port := u.Port()
	if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
		port = ""
	}
	// Rebuild the host without the "www." prefix, keeping IPv6 brackets: an
	// unbracketed "https://::1/" no longer parses, and callers that ignored the
	// parse error then dereferenced a nil *url.URL.
	hostForURL := host
	if strings.Contains(hostForURL, "%") {
		hostForURL = strings.Replace(hostForURL, "%", "%25", 1)
	}
	switch {
	case port != "":
		u.Host = net.JoinHostPort(hostForURL, port)
	case strings.Contains(hostForURL, ":"):
		u.Host = "[" + hostForURL + "]"
	default:
		u.Host = hostForURL
	}
	// Keep the original path/query for display; normalize only the duplicate key.
	display := *u
	if display.Path == "" {
		display.Path = "/"
	}
	key := *u
	key.Fragment = ""
	key.Path = strings.TrimRight(key.Path, "/")
	if key.Path == "" {
		key.Path = "/"
	}
	q := key.Query()
	for k := range q {
		lk := strings.ToLower(k)
		if trackingParams[lk] || strings.HasPrefix(lk, "utm_") {
			q.Del(k)
		}
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	vals := url.Values{}
	for _, k := range keys {
		vs := q[k]
		sort.Strings(vs)
		for _, v := range vs {
			vals.Add(k, v)
		}
	}
	key.RawQuery = vals.Encode()
	key.Scheme = "https"
	return NormalizedURL{
		Link:         display.String(),
		Domain:       host,
		DuplicateKey: key.String(),
	}, nil
}
