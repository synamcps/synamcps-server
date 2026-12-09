package access

import "testing"

func TestS3ObjectPrefix(t *testing.T) {
	if got := s3ObjectPrefix("", "", "Invoices!"); got != "synamcps/invoices/" {
		t.Fatalf("empty naming: %q", got)
	}
	if got := s3ObjectPrefix("", "tenant1/", "docs"); got != "docs/" {
		t.Fatalf("key_prefix alone: %q", got)
	}
	if got := s3ObjectPrefix("tenant1", "tenant1/", "docs"); got != "docs/" {
		t.Fatalf("same as key_prefix: %q", got)
	}
	if got := s3ObjectPrefix("synamcps", "", "docs"); got != "synamcps/docs/" {
		t.Fatalf("named server: %q", got)
	}
}

func TestSanitizeS3Slug(t *testing.T) {
	if got := SanitizeS3Slug(" My Bucket "); got != "my-bucket" {
		t.Fatalf("got %q", got)
	}
}