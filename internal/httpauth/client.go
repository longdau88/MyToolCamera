package httpauth

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"mytoolcamera/internal/model"
)

const defaultMaxResponseBytes = 2 * 1024 * 1024

var (
	digestStartRe  = regexp.MustCompile(`(?i)(?:^|,\s*)Digest\s+`)
	nextSchemeRe   = regexp.MustCompile(`(?i),\s*(?:Basic|Bearer|NTLM|Negotiate)\s+`)
	digestParamRe  = regexp.MustCompile(`([a-zA-Z0-9_-]+)=(?:"([^"]*)"|([^,\s]+))`)
	basicSchemeRe  = regexp.MustCompile(`(?i)(?:^|,\s*)Basic\s+`)
)

// RequestOptions configures an HTTP request with optional auth retry.
type RequestOptions struct {
	Method           string
	Headers          map[string]string
	Body             string
	Auth             *model.Auth
	Timeout          time.Duration
	MaxResponseBytes int64
}

// Response represents the buffered HTTP response.
type Response struct {
	StatusCode int
	Headers    http.Header
	Body       string
	RawBody    []byte
	Truncated  bool
}

func hashDigest(algo, data string) string {
	if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(algo)), "SHA-256") {
		sum := sha256.Sum256([]byte(data))
		return hex.EncodeToString(sum[:])
	}
	sum := md5.Sum([]byte(data))
	return hex.EncodeToString(sum[:])
}

// ParseDigestChallenge extracts Digest parameters from a single or multi-scheme WWW-Authenticate header.
func ParseDigestChallenge(headers []string) map[string]string {
	if len(headers) == 0 {
		return nil
	}
	raw := strings.Join(headers, ", ")
	loc := digestStartRe.FindStringIndex(raw)
	if loc == nil {
		return nil
	}

	str := raw[loc[1]:]
	if next := nextSchemeRe.FindStringIndex(str); next != nil {
		str = str[:next[0]]
	}

	params := make(map[string]string)
	matches := digestParamRe.FindAllStringSubmatch(str, -1)
	for _, m := range matches {
		if m[2] != "" {
			params[m[1]] = m[2]
		} else {
			params[m[1]] = m[3]
		}
	}
	if len(params) == 0 {
		return nil
	}
	return params
}

// BuildDigestHeader builds an HTTP Digest Authorization header.
func BuildDigestHeader(method, uri, username, password string, challenge map[string]string) string {
	realm := challenge["realm"]
	nonce := challenge["nonce"]
	qopRaw := challenge["qop"]
	algorithm := challenge["algorithm"]
	if algorithm == "" {
		algorithm = "MD5"
	}
	nc := "00000001"

	cnonceBytes := make([]byte, 8)
	_, _ = rand.Read(cnonceBytes)
	cnonce := hex.EncodeToString(cnonceBytes)

	ha1 := hashDigest(algorithm, fmt.Sprintf("%s:%s:%s", username, realm, password))
	ha2 := hashDigest(algorithm, fmt.Sprintf("%s:%s", strings.ToUpper(method), uri))

	qop := ""
	if qopRaw != "" {
		parts := strings.Split(qopRaw, ",")
		for _, p := range parts {
			trimmed := strings.ToLower(strings.TrimSpace(p))
			if trimmed == "auth" {
				qop = "auth"
				break
			}
			if qop == "" && trimmed != "" {
				qop = trimmed
			}
		}
	}

	var response string
	if qop != "" {
		response = hashDigest(algorithm, fmt.Sprintf("%s:%s:%s:%s:%s:%s", ha1, nonce, nc, cnonce, qop, ha2))
	} else {
		response = hashDigest(algorithm, fmt.Sprintf("%s:%s:%s", ha1, nonce, ha2))
	}

	parts := []string{
		fmt.Sprintf(`username="%s"`, username),
		fmt.Sprintf(`realm="%s"`, realm),
		fmt.Sprintf(`nonce="%s"`, nonce),
		fmt.Sprintf(`uri="%s"`, uri),
		fmt.Sprintf(`response="%s"`, response),
	}
	if opaque := challenge["opaque"]; opaque != "" {
		parts = append(parts, fmt.Sprintf(`opaque="%s"`, opaque))
	}
	if algorithm != "" {
		parts = append(parts, fmt.Sprintf(`algorithm=%s`, algorithm))
	}
	if qop != "" {
		parts = append(parts, fmt.Sprintf(`qop=%s`, qop))
		parts = append(parts, fmt.Sprintf(`nc=%s`, nc))
		parts = append(parts, fmt.Sprintf(`cnonce="%s"`, cnonce))
	}
	return "Digest " + strings.Join(parts, ", ")
}

func doRawRequest(ctx context.Context, targetURL string, method string, headers map[string]string, body string, timeout time.Duration, maxBytes int64) (*Response, error) {
	if method == "" {
		method = http.MethodGet
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if maxBytes <= 0 {
		maxBytes = defaultMaxResponseBytes
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var bodyReader io.Reader
	if body != "" {
		bodyReader = bytes.NewBufferString(body)
	}

	req, err := http.NewRequestWithContext(reqCtx, method, targetURL, bodyReader)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	transport := &http.Transport{
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: true},
		DisableKeepAlives: true,
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	limited, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	truncated := false
	if int64(len(limited)) > maxBytes {
		limited = limited[:maxBytes]
		truncated = true
	}

	return &Response{
		StatusCode: resp.StatusCode,
		Headers:    resp.Header,
		Body:       string(limited),
		RawBody:    limited,
		Truncated:  truncated,
	}, nil
}

// Request performs an HTTP request with automatic Digest / Basic Auth retry on HTTP 401.
func Request(ctx context.Context, targetURL string, opts RequestOptions) (*Response, error) {
	headers := make(map[string]string, len(opts.Headers)+1)
	for k, v := range opts.Headers {
		headers[k] = v
	}

	first, err := doRawRequest(ctx, targetURL, opts.Method, headers, opts.Body, opts.Timeout, opts.MaxResponseBytes)
	if err != nil {
		return nil, err
	}
	if first.StatusCode != http.StatusUnauthorized || opts.Auth == nil || opts.Auth.Username == "" {
		return first, nil
	}

	wwwAuthVals := first.Headers.Values("WWW-Authenticate")
	parsed, err := url.Parse(targetURL)
	if err != nil {
		return first, nil
	}
	uri := parsed.RequestURI()

	retryHeaders := make(map[string]string, len(headers)+1)
	for k, v := range headers {
		retryHeaders[k] = v
	}

	if challenge := ParseDigestChallenge(wwwAuthVals); challenge != nil {
		method := opts.Method
		if method == "" {
			method = http.MethodGet
		}
		retryHeaders["Authorization"] = BuildDigestHeader(method, uri, opts.Auth.Username, opts.Auth.Password, challenge)
	} else if basicSchemeRe.MatchString(strings.Join(wwwAuthVals, ", ")) || opts.Auth.Username != "" {
		token := base64.StdEncoding.EncodeToString([]byte(opts.Auth.Username + ":" + opts.Auth.Password))
		retryHeaders["Authorization"] = "Basic " + token
	}

	return doRawRequest(ctx, targetURL, opts.Method, retryHeaders, opts.Body, opts.Timeout, opts.MaxResponseBytes)
}
