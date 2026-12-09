package s3api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

var (
	ErrInvalidSignature = errors.New("invalid signature")
	ErrExpiredSignature = errors.New("signature expired")
)

type AuthResult struct {
	AccessKeyID string
	SignedHeaders []string
	Region      string
	AmzDate     time.Time
	PayloadHash string
}

func parseAuthorization(h string) (algorithm, credential, signedHeaders, signature string, ok bool) {
	h = strings.TrimSpace(h)
	if !strings.HasPrefix(h, "AWS4-HMAC-SHA256 ") {
		return "", "", "", "", false
	}
	parts := strings.Split(h[len("AWS4-HMAC-SHA256 "):], ",")
	vals := map[string]string{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if i := strings.IndexByte(p, '='); i > 0 {
			vals[p[:i]] = strings.Trim(p[i+1:], " ")
		}
	}
	cred, ok1 := vals["Credential"]
	sh, ok2 := vals["SignedHeaders"]
	sig, ok3 := vals["Signature"]
	if !ok1 || !ok2 || !ok3 {
		return "", "", "", "", false
	}
	return "AWS4-HMAC-SHA256", cred, sh, sig, true
}

func verifySigV4(r *http.Request, body []byte, secret, region string) (AuthResult, error) {
	auth := r.Header.Get("Authorization")
	if auth == "" && r.URL.Query().Get("X-Amz-Algorithm") == "AWS4-HMAC-SHA256" {
		return verifyPresigned(r, body, secret, region)
	}
	_, credential, signedHeaders, signature, ok := parseAuthorization(auth)
	if !ok {
		return AuthResult{}, ErrInvalidSignature
	}
	credParts := strings.Split(credential, "/")
	if len(credParts) < 5 {
		return AuthResult{}, ErrInvalidSignature
	}
	accessKey := credParts[0]
	dateStamp := credParts[1]
	credRegion := credParts[2]
	if region != "" && credRegion != region && credRegion != "us-east-1" {
		// Allow configured region; many clients send us-east-1.
		_ = region
	}
	amzDate := r.Header.Get("X-Amz-Date")
	if amzDate == "" {
		amzDate = r.Header.Get("Date")
	}
	t, err := time.Parse("20060102T150405Z", amzDate)
	if err != nil {
		return AuthResult{}, ErrInvalidSignature
	}
	if time.Since(t) > 15*time.Minute || time.Until(t) > 15*time.Minute {
		return AuthResult{}, ErrExpiredSignature
	}
	payloadHash := r.Header.Get("X-Amz-Content-Sha256")
	if payloadHash == "" {
		sum := sha256.Sum256(body)
		payloadHash = hex.EncodeToString(sum[:])
	} else if payloadHash != "UNSIGNED-PAYLOAD" && !strings.HasPrefix(payloadHash, "STREAMING-") {
		sum := sha256.Sum256(body)
		if !hmac.Equal([]byte(strings.ToLower(payloadHash)), []byte(hex.EncodeToString(sum[:]))) {
			return AuthResult{}, ErrInvalidSignature
		}
	}
	canonicalURI := pathForCanonical(r.URL.EscapedPath())
	canonicalQuery := canonicalQueryString(r.URL.Query())
	canonicalHeaders, signedList := canonicalHeaders(r, signedHeaders)
	canonicalRequest := strings.Join([]string{
		r.Method,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders,
		signedList,
		payloadHash,
	}, "\n")
	crHash := sha256.Sum256([]byte(canonicalRequest))
	scope := strings.Join([]string{dateStamp, credRegion, "s3", "aws4_request"}, "/")
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		hex.EncodeToString(crHash[:]),
	}, "\n")
	signingKey := deriveSigningKey(secret, dateStamp, credRegion, "s3")
	expected := hex.EncodeToString(hmacSHA256(signingKey, []byte(stringToSign)))
	if !hmac.Equal([]byte(expected), []byte(strings.ToLower(signature))) &&
		!hmac.Equal([]byte(expected), []byte(signature)) {
		return AuthResult{}, ErrInvalidSignature
	}
	return AuthResult{
		AccessKeyID:   accessKey,
		SignedHeaders: strings.Split(signedList, ";"),
		Region:        credRegion,
		AmzDate:       t,
		PayloadHash:   payloadHash,
	}, nil
}

func verifyPresigned(r *http.Request, body []byte, secret, region string) (AuthResult, error) {
	q := r.URL.Query()
	credential := q.Get("X-Amz-Credential")
	credParts := strings.Split(credential, "/")
	if len(credParts) < 5 {
		return AuthResult{}, ErrInvalidSignature
	}
	accessKey := credParts[0]
	dateStamp := credParts[1]
	credRegion := credParts[2]
	amzDate := q.Get("X-Amz-Date")
	t, err := time.Parse("20060102T150405Z", amzDate)
	if err != nil {
		return AuthResult{}, ErrInvalidSignature
	}
	expires := q.Get("X-Amz-Expires")
	if expires != "" {
		// Basic expiry check relative to amz date is optional for demo; skip strictness.
		_ = expires
	}
	signedHeaders := q.Get("X-Amz-SignedHeaders")
	signature := q.Get("X-Amz-Signature")
	payloadHash := q.Get("X-Amz-Content-Sha256")
	if payloadHash == "" {
		payloadHash = "UNSIGNED-PAYLOAD"
	}
	// Build query without signature.
	qq := url.Values{}
	for k, vs := range q {
		if strings.EqualFold(k, "X-Amz-Signature") {
			continue
		}
		for _, v := range vs {
			qq.Add(k, v)
		}
	}
	canonicalURI := pathForCanonical(r.URL.EscapedPath())
	canonicalQuery := canonicalQueryString(qq)
	canonicalHeaders, signedList := canonicalHeaders(r, signedHeaders)
	canonicalRequest := strings.Join([]string{
		r.Method, canonicalURI, canonicalQuery, canonicalHeaders, signedList, payloadHash,
	}, "\n")
	crHash := sha256.Sum256([]byte(canonicalRequest))
	scope := strings.Join([]string{dateStamp, credRegion, "s3", "aws4_request"}, "/")
	stringToSign := strings.Join([]string{"AWS4-HMAC-SHA256", amzDate, scope, hex.EncodeToString(crHash[:])}, "\n")
	signingKey := deriveSigningKey(secret, dateStamp, credRegion, "s3")
	expected := hex.EncodeToString(hmacSHA256(signingKey, []byte(stringToSign)))
	if !hmac.Equal([]byte(expected), []byte(signature)) {
		return AuthResult{}, ErrInvalidSignature
	}
	_ = body
	_ = region
	return AuthResult{AccessKeyID: accessKey, Region: credRegion, AmzDate: t, PayloadHash: payloadHash}, nil
}

func pathForCanonical(p string) string {
	if p == "" {
		return "/"
	}
	return p
}

func canonicalQueryString(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		vs := q[k]
		sort.Strings(vs)
		ek := uriEncode(k, true)
		for _, v := range vs {
			parts = append(parts, ek+"="+uriEncode(v, true))
		}
	}
	return strings.Join(parts, "&")
}

func canonicalHeaders(r *http.Request, signedHeaders string) (string, string) {
	wanted := strings.Split(strings.ToLower(signedHeaders), ";")
	sort.Strings(wanted)
	var b strings.Builder
	for _, h := range wanted {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}
		var val string
		if h == "host" {
			val = r.Host
			if val == "" {
				val = r.Header.Get("Host")
			}
		} else {
			vals := r.Header.Values(http.CanonicalHeaderKey(h))
			val = strings.Join(vals, ",")
		}
		val = strings.Join(strings.Fields(val), " ")
		b.WriteString(h)
		b.WriteByte(':')
		b.WriteString(val)
		b.WriteByte('\n')
	}
	return b.String(), strings.Join(wanted, ";")
}

func deriveSigningKey(secret, date, region, service string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+secret), []byte(date))
	kRegion := hmacSHA256(kDate, []byte(region))
	kService := hmacSHA256(kRegion, []byte(service))
	return hmacSHA256(kService, []byte("aws4_request"))
}

func hmacSHA256(key, data []byte) []byte {
	m := hmac.New(sha256.New, key)
	_, _ = m.Write(data)
	return m.Sum(nil)
}

func uriEncode(s string, encodeSlash bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' || (!encodeSlash && c == '/') {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteString(strings.ToUpper(hex.EncodeToString([]byte{c})))
		}
	}
	return b.String()
}

func readBodyLimited(r *http.Request, max int64) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	defer r.Body.Close()
	return io.ReadAll(io.LimitReader(r.Body, max))
}
