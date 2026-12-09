package blob

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/synamcps/synamcps-server/internal/config"
)

type ObjectInfo struct {
	Key          string
	Size         int64
	ETag         string
	LastModified time.Time
	ContentType  string
}

type Store struct {
	mu     sync.RWMutex
	blobs  map[string][]byte
	meta   map[string]ObjectInfo
	s3     *minio.Client
	bucket string
	prefix string
}

func NewStore(cfg config.Config) (*Store, error) {
	s := &Store{
		blobs:  map[string][]byte{},
		meta:   map[string]ObjectInfo{},
		bucket: cfg.S3.Bucket,
		prefix: normalizeKeyPrefix(cfg.S3.KeyPrefix),
	}
	if cfg.S3.Endpoint == "" {
		return s, nil
	}
	endpoint := strings.TrimPrefix(strings.TrimPrefix(cfg.S3.Endpoint, "http://"), "https://")
	client, err := minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.AccessKey(), cfg.SecretKey(), ""),
		Secure: cfg.S3.UseSSL || strings.HasPrefix(cfg.S3.Endpoint, "https://"),
	})
	if err != nil {
		return nil, err
	}
	s.s3 = client
	if err := s.ensureBucket(context.Background()); err != nil {
		return nil, err
	}
	return s, nil
}

func normalizeKeyPrefix(prefix string) string {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		return ""
	}
	return strings.TrimRight(prefix, "/") + "/"
}

func (s *Store) objectKey(key string) string {
	key = strings.TrimLeft(key, "/")
	if s.prefix == "" {
		return key
	}
	return s.prefix + key
}

func (s *Store) Put(_ context.Context, key string, payload []byte) error {
	return s.PutWithContentType(context.Background(), key, payload, "")
}

func (s *Store) PutWithContentType(_ context.Context, key string, payload []byte, contentType string) error {
	key = s.objectKey(key)
	opts := minio.PutObjectOptions{}
	if contentType != "" {
		opts.ContentType = contentType
	}
	if s.s3 != nil {
		info, err := s.s3.PutObject(context.Background(), s.bucket, key, bytes.NewReader(payload), int64(len(payload)), opts)
		if err != nil {
			return err
		}
		_ = info
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]byte, len(payload))
	copy(cp, payload)
	s.blobs[key] = cp
	s.meta[key] = ObjectInfo{
		Key:          key,
		Size:         int64(len(cp)),
		ETag:         etagOf(cp),
		LastModified: time.Now().UTC(),
		ContentType:  contentType,
	}
	return nil
}

func (s *Store) Get(_ context.Context, key string) ([]byte, bool, error) {
	key = s.objectKey(key)
	if s.s3 != nil {
		obj, err := s.s3.GetObject(context.Background(), s.bucket, key, minio.GetObjectOptions{})
		if err != nil {
			return nil, false, err
		}
		defer obj.Close()
		st, err := obj.Stat()
		if err != nil {
			if isNotFound(err) {
				return nil, false, nil
			}
			return nil, false, err
		}
		_ = st
		data, err := io.ReadAll(obj)
		if err != nil {
			return nil, false, err
		}
		return data, true, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.blobs[key]
	if !ok {
		return nil, false, nil
	}
	cp := make([]byte, len(v))
	copy(cp, v)
	return cp, true, nil
}

func (s *Store) Stat(_ context.Context, key string) (ObjectInfo, bool, error) {
	full := s.objectKey(key)
	if s.s3 != nil {
		info, err := s.s3.StatObject(context.Background(), s.bucket, full, minio.StatObjectOptions{})
		if err != nil {
			if isNotFound(err) {
				return ObjectInfo{}, false, nil
			}
			return ObjectInfo{}, false, err
		}
		return ObjectInfo{
			Key:          key,
			Size:         info.Size,
			ETag:         strings.Trim(info.ETag, `"`),
			LastModified: info.LastModified.UTC(),
			ContentType:  info.ContentType,
		}, true, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	m, ok := s.meta[full]
	if !ok {
		if v, ok2 := s.blobs[full]; ok2 {
			return ObjectInfo{Key: key, Size: int64(len(v)), ETag: etagOf(v)}, true, nil
		}
		return ObjectInfo{}, false, nil
	}
	m.Key = key
	return m, true, nil
}

func (s *Store) Delete(_ context.Context, key string) error {
	full := s.objectKey(key)
	if s.s3 != nil {
		return s.s3.RemoveObject(context.Background(), s.bucket, full, minio.RemoveObjectOptions{})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.blobs, full)
	delete(s.meta, full)
	return nil
}

func (s *Store) List(_ context.Context, prefix string) ([]ObjectInfo, error) {
	fullPrefix := s.objectKey(prefix)
	out := []ObjectInfo{}
	if s.s3 != nil {
		for obj := range s.s3.ListObjects(context.Background(), s.bucket, minio.ListObjectsOptions{
			Prefix:    fullPrefix,
			Recursive: true,
		}) {
			if obj.Err != nil {
				return nil, obj.Err
			}
			rel := obj.Key
			if s.prefix != "" && strings.HasPrefix(rel, s.prefix) {
				rel = strings.TrimPrefix(rel, s.prefix)
			}
			out = append(out, ObjectInfo{
				Key:          rel,
				Size:         obj.Size,
				ETag:         strings.Trim(obj.ETag, `"`),
				LastModified: obj.LastModified.UTC(),
				ContentType:  obj.ContentType,
			})
		}
		return out, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for k, v := range s.blobs {
		if !strings.HasPrefix(k, fullPrefix) {
			continue
		}
		rel := k
		if s.prefix != "" && strings.HasPrefix(rel, s.prefix) {
			rel = strings.TrimPrefix(rel, s.prefix)
		}
		m := s.meta[k]
		if m.Size == 0 {
			m.Size = int64(len(v))
			m.ETag = etagOf(v)
		}
		m.Key = rel
		out = append(out, m)
	}
	return out, nil
}

// Compose concatenates part keys into dest (relative keys). Used for multipart complete.
func (s *Store) Compose(ctx context.Context, dest string, parts []string) error {
	var buf bytes.Buffer
	for _, p := range parts {
		data, ok, err := s.Get(ctx, p)
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("multipart part missing: " + p)
		}
		if _, err := buf.Write(data); err != nil {
			return err
		}
	}
	if err := s.Put(ctx, dest, buf.Bytes()); err != nil {
		return err
	}
	for _, p := range parts {
		_ = s.Delete(ctx, p)
	}
	return nil
}

func (s *Store) ensureBucket(ctx context.Context) error {
	if s.s3 == nil {
		return nil
	}
	if s.bucket == "" {
		return errors.New("s3 bucket is empty")
	}
	exists, err := s.s3.BucketExists(ctx, s.bucket)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	return s.s3.MakeBucket(ctx, s.bucket, minio.MakeBucketOptions{})
}

func (s *Store) Ping(ctx context.Context) error {
	if s.s3 == nil {
		return nil
	}
	_, err := s.s3.BucketExists(ctx, s.bucket)
	return err
}

func etagOf(b []byte) string {
	sum := md5.Sum(b)
	return hex.EncodeToString(sum[:])
}

func isNotFound(err error) bool {
	if err == nil {
		return false
	}
	var er minio.ErrorResponse
	if errors.As(err, &er) {
		return er.Code == "NoSuchKey" || er.StatusCode == 404
	}
	msg := err.Error()
	return strings.Contains(msg, "NoSuchKey") || strings.Contains(msg, "The specified key does not exist")
}
