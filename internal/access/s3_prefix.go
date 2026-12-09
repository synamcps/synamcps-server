package access

import (
	"regexp"
	"strings"
)

var s3SlugSanitizer = regexp.MustCompile(`[^a-zA-Z0-9._-]`)

// SanitizeS3Slug keeps DNS-safe characters for virtual bucket names.
func SanitizeS3Slug(slug string) string {
	slug = strings.TrimSpace(slug)
	slug = s3SlugSanitizer.ReplaceAllString(slug, "-")
	slug = strings.Trim(slug, "-.")
	if slug == "" {
		slug = "bucket"
	}
	return strings.ToLower(slug)
}

// s3ObjectPrefix returns the relative prefix stored on the data object
// (blob.Store still prepends s3.key_prefix).
//
// Physical key: {key_prefix}{server}/{slug}/{key}
// If serverName is empty, use key_prefix without slash as identity and avoid
// doubling when key_prefix already is that name → prefix is just "{slug}/".
func s3ObjectPrefix(serverName, keyPrefix, slug string) string {
	slug = SanitizeS3Slug(slug)
	server := strings.TrimSpace(serverName)
	kp := strings.Trim(strings.TrimSpace(keyPrefix), "/")
	if server == "" {
		if kp != "" {
			// Tenant prefix already identifies the server; do not nest another name.
			return slug + "/"
		}
		server = "synamcps"
	}
	if kp != "" && strings.EqualFold(kp, server) {
		return slug + "/"
	}
	return server + "/" + slug + "/"
}
