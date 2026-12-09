package s3api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestVerifySigV4Roundtrip(t *testing.T) {
	secret := "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
	accessKey := "AKIAIOSFODNN7EXAMPLE"
	region := "us-east-1"
	body := []byte("Hello")
	sum := sha256.Sum256(body)
	payloadHash := hex.EncodeToString(sum[:])
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")

	req := httptest.NewRequest(http.MethodPut, "http://localhost/s3/invoices/a.txt", bytes.NewReader(body))
	req.Host = "localhost"
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	req.Header.Set("Host", "localhost")

	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalHeaders := "host:localhost\nx-amz-content-sha256:" + payloadHash + "\nx-amz-date:" + amzDate + "\n"
	canonicalRequest := strings.Join([]string{
		"PUT", "/s3/invoices/a.txt", "", canonicalHeaders, signedHeaders, payloadHash,
	}, "\n")
	crHash := sha256.Sum256([]byte(canonicalRequest))
	scope := dateStamp + "/" + region + "/s3/aws4_request"
	stringToSign := strings.Join([]string{"AWS4-HMAC-SHA256", amzDate, scope, hex.EncodeToString(crHash[:])}, "\n")
	signingKey := deriveSigningKey(secret, dateStamp, region, "s3")
	sig := hex.EncodeToString(hmacSHA256(signingKey, []byte(stringToSign)))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+accessKey+"/"+scope+", SignedHeaders="+signedHeaders+", Signature="+sig)

	got, err := verifySigV4(req, body, secret, region)
	if err != nil {
		t.Fatal(err)
	}
	if got.AccessKeyID != accessKey {
		t.Fatalf("access key %q", got.AccessKeyID)
	}

	bad := append([]byte{}, body...)
	bad[0] ^= 0xff
	if _, err := verifySigV4(req, bad, secret, region); err == nil {
		t.Fatal("expected signature failure on tampered body")
	}
}

func TestDecodeAWSChunked(t *testing.T) {
	raw := []byte("5;chunk-signature=abc\r\nHello\r\n0;chunk-signature=def\r\n\r\n")
	out, err := decodeAWSChunked(raw)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "Hello" {
		t.Fatalf("got %q", out)
	}
}
