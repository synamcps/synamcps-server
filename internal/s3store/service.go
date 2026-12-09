package s3store

import (
	"context"
	"encoding/base64"
	"errors"
	"path"
	"strings"

	"github.com/synamcps/synamcps-server/internal/models"
	"github.com/synamcps/synamcps-server/internal/policy"
	"github.com/synamcps/synamcps-server/internal/storage/blob"
)

var (
	ErrInvalidKey = errors.New("invalid object key")
	ErrNotFound   = errors.New("object not found")
)

type Service struct {
	blob *blob.Store
}

func NewService(b *blob.Store) *Service {
	return &Service{blob: b}
}

func (s *Service) Blob() *blob.Store { return s.blob }

func NormalizeKey(key string) (string, error) {
	key = strings.TrimSpace(key)
	key = strings.TrimLeft(key, "/")
	if key == "" || strings.Contains(key, `\`) {
		return "", ErrInvalidKey
	}
	cleaned := path.Clean(key)
	if cleaned == "." || cleaned == ".." || cleaned == "" ||
		strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return "", ErrInvalidKey
	}
	if strings.HasPrefix(cleaned, "/") {
		return "", ErrInvalidKey
	}
	return cleaned, nil
}

func (s *Service) objectPrefix(scope *policy.Scope) string {
	p := scope.Object.S3Prefix
	if p == "" {
		p = scope.Object.Slug + "/"
	}
	if !strings.HasSuffix(p, "/") {
		p += "/"
	}
	return p
}

func (s *Service) fullKey(scope *policy.Scope, relative string) (string, error) {
	rel, err := NormalizeKey(relative)
	if err != nil {
		return "", err
	}
	return s.objectPrefix(scope) + rel, nil
}

func (s *Service) Put(ctx context.Context, scope *policy.Scope, key string, body []byte, contentType string) (blob.ObjectInfo, error) {
	if scope == nil || scope.Kind() != models.ObjectKindS3 {
		return blob.ObjectInfo{}, policy.ErrKindMismatch
	}
	full, err := s.fullKey(scope, key)
	if err != nil {
		_ = scope.Rollback(ctx)
		return blob.ObjectInfo{}, err
	}
	if err := s.blob.PutWithContentType(ctx, full, body, contentType); err != nil {
		_ = scope.Rollback(ctx)
		return blob.ObjectInfo{}, err
	}
	info, _, _ := s.blob.Stat(ctx, full)
	info.Key = key
	_ = scope.Commit(ctx)
	return info, nil
}

func (s *Service) Get(ctx context.Context, scope *policy.Scope, key string) ([]byte, blob.ObjectInfo, error) {
	if scope == nil || scope.Kind() != models.ObjectKindS3 {
		return nil, blob.ObjectInfo{}, policy.ErrKindMismatch
	}
	full, err := s.fullKey(scope, key)
	if err != nil {
		_ = scope.Rollback(ctx)
		return nil, blob.ObjectInfo{}, err
	}
	data, ok, err := s.blob.Get(ctx, full)
	if err != nil {
		_ = scope.Rollback(ctx)
		return nil, blob.ObjectInfo{}, err
	}
	if !ok {
		_ = scope.Rollback(ctx)
		return nil, blob.ObjectInfo{}, ErrNotFound
	}
	info, _, _ := s.blob.Stat(ctx, full)
	info.Key = key
	_ = scope.Commit(ctx)
	return data, info, nil
}

func (s *Service) Stat(ctx context.Context, scope *policy.Scope, key string) (blob.ObjectInfo, error) {
	if scope == nil || scope.Kind() != models.ObjectKindS3 {
		return blob.ObjectInfo{}, policy.ErrKindMismatch
	}
	full, err := s.fullKey(scope, key)
	if err != nil {
		_ = scope.Rollback(ctx)
		return blob.ObjectInfo{}, err
	}
	info, ok, err := s.blob.Stat(ctx, full)
	if err != nil {
		_ = scope.Rollback(ctx)
		return blob.ObjectInfo{}, err
	}
	if !ok {
		_ = scope.Rollback(ctx)
		return blob.ObjectInfo{}, ErrNotFound
	}
	info.Key = key
	_ = scope.Commit(ctx)
	return info, nil
}

func (s *Service) Delete(ctx context.Context, scope *policy.Scope, key string) error {
	if scope == nil || scope.Kind() != models.ObjectKindS3 {
		return policy.ErrKindMismatch
	}
	full, err := s.fullKey(scope, key)
	if err != nil {
		_ = scope.Rollback(ctx)
		return err
	}
	if err := s.blob.Delete(ctx, full); err != nil {
		_ = scope.Rollback(ctx)
		return err
	}
	return scope.Commit(ctx)
}

type ListResult struct {
	Objects     []blob.ObjectInfo `json:"objects"`
	CommonPrefs []string          `json:"commonPrefixes,omitempty"`
	IsTruncated bool              `json:"isTruncated"`
	NextToken   string            `json:"nextToken,omitempty"`
}

func (s *Service) List(ctx context.Context, scope *policy.Scope, prefix, delimiter, marker string, maxKeys int) (ListResult, error) {
	if scope == nil || scope.Kind() != models.ObjectKindS3 {
		return ListResult{}, policy.ErrKindMismatch
	}
	if maxKeys <= 0 {
		maxKeys = 1000
	}
	prefix = strings.TrimLeft(prefix, "/")
	base := s.objectPrefix(scope)
	listed, err := s.blob.List(ctx, base+prefix)
	if err != nil {
		_ = scope.Rollback(ctx)
		return ListResult{}, err
	}
	out := ListResult{}
	prefs := map[string]struct{}{}
	for _, obj := range listed {
		rel := strings.TrimPrefix(obj.Key, base)
		if marker != "" && rel <= marker {
			continue
		}
		if delimiter != "" {
			rest := strings.TrimPrefix(rel, prefix)
			if i := strings.Index(rest, delimiter); i >= 0 {
				cp := prefix + rest[:i+len(delimiter)]
				prefs[cp] = struct{}{}
				continue
			}
		}
		obj.Key = rel
		out.Objects = append(out.Objects, obj)
		if len(out.Objects)+len(prefs) >= maxKeys {
			out.IsTruncated = true
			out.NextToken = rel
			break
		}
	}
	for p := range prefs {
		out.CommonPrefs = append(out.CommonPrefs, p)
	}
	_ = scope.Commit(ctx)
	return out, nil
}

// Exec handles MCP/JSON catalog methods.
func (s *Service) Exec(ctx context.Context, scope *policy.Scope, method string, params map[string]any) (any, error) {
	key, _ := params["key"].(string)
	switch method {
	case "list":
		prefix, _ := params["prefix"].(string)
		delimiter, _ := params["delimiter"].(string)
		marker, _ := params["marker"].(string)
		maxKeys := 1000
		if v, ok := params["maxKeys"].(float64); ok {
			maxKeys = int(v)
		}
		return s.List(ctx, scope, prefix, delimiter, marker, maxKeys)
	case "stat":
		return s.Stat(ctx, scope, key)
	case "get":
		data, info, err := s.Get(ctx, scope, key)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"key":          info.Key,
			"size":         info.Size,
			"etag":         info.ETag,
			"contentType":  info.ContentType,
			"bodyBase64":   base64.StdEncoding.EncodeToString(data),
			"lastModified": info.LastModified,
		}, nil
	case "put":
		var body []byte
		if b64, ok := params["bodyBase64"].(string); ok && b64 != "" {
			var err error
			body, err = base64.StdEncoding.DecodeString(b64)
			if err != nil {
				_ = scope.Rollback(ctx)
				return nil, err
			}
		} else if text, ok := params["body"].(string); ok {
			body = []byte(text)
		}
		ct, _ := params["contentType"].(string)
		return s.Put(ctx, scope, key, body, ct)
	case "delete":
		if err := s.Delete(ctx, scope, key); err != nil {
			return nil, err
		}
		return map[string]any{"deleted": true, "key": key}, nil
	default:
		_ = scope.Rollback(ctx)
		return nil, policy.ErrUnknownMethod
	}
}

func (s *Service) MultipartPartKey(scope *policy.Scope, uploadID string, partNumber int) string {
	return s.objectPrefix(scope) + ".multipart/" + uploadID + "/" + itoa(partNumber)
}

func (s *Service) MultipartMetaPrefix(scope *policy.Scope, uploadID string) string {
	return s.objectPrefix(scope) + ".multipart/" + uploadID + "/"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
