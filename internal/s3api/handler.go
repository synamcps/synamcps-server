package s3api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/synamcps/synamcps-server/internal/access"
	"github.com/synamcps/synamcps-server/internal/models"
	"github.com/synamcps/synamcps-server/internal/policy"
	"github.com/synamcps/synamcps-server/internal/s3store"
)

type Handler struct {
	Access   *access.Service
	Opener   *policy.Opener
	Store    *s3store.Service
	Creds    *CredStore
	Region   string
	MaxBytes int64
}

func (h *Handler) Register(mux *http.ServeMux) {
	mux.Handle("/s3/", http.HandlerFunc(h.serve))
	mux.Handle("/s3", http.HandlerFunc(h.serve))
}

func (h *Handler) serve(w http.ResponseWriter, r *http.Request) {
	max := h.MaxBytes
	if max <= 0 {
		max = 40 << 20
	}
	path := strings.TrimPrefix(r.URL.Path, "/s3")
	path = strings.TrimPrefix(path, "/")

	// Read body early for signature (except streaming chunked — decoded below).
	rawBody, err := readBodyLimited(r, max+1024)
	if err != nil {
		writeS3Error(w, http.StatusBadRequest, "InvalidRequest", err.Error(), r.URL.Path)
		return
	}
	payloadHash := r.Header.Get("X-Amz-Content-Sha256")
	body := rawBody
	if strings.HasPrefix(payloadHash, "STREAMING-") || strings.Contains(strings.ToLower(r.Header.Get("Content-Encoding")), "aws-chunked") {
		decoded, err := decodeAWSChunked(rawBody)
		if err != nil {
			writeS3Error(w, http.StatusBadRequest, "InvalidRequest", "aws-chunked decode failed", r.URL.Path)
			return
		}
		body = decoded
	}

	accessKey := extractAccessKey(r)
	if accessKey == "" {
		writeS3Error(w, http.StatusForbidden, "AccessDenied", "missing credentials", r.URL.Path)
		return
	}
	cred, err := h.Creds.GetSecret(r.Context(), accessKey)
	if err != nil {
		writeS3Error(w, http.StatusForbidden, "InvalidAccessKeyId", "unknown access key", r.URL.Path)
		return
	}
	// For streaming payloads aws signs UNSIGNED-PAYLOAD or STREAMING-...; verify with original raw for non-streaming.
	verifyBody := body
	if payloadHash == "UNSIGNED-PAYLOAD" || strings.HasPrefix(payloadHash, "STREAMING-") {
		verifyBody = nil
	}
	if _, err := verifySigV4(r, verifyBody, cred.Secret, h.Region); err != nil {
		writeS3Error(w, http.StatusForbidden, "SignatureDoesNotMatch", err.Error(), r.URL.Path)
		return
	}

	p := models.Principal{SubjectKey: cred.SubjectKey, AuthSource: "s3api"}
	ac := models.APIAccessContext{}

	if path == "" {
		h.listBuckets(w, r, p, ac)
		return
	}
	parts := strings.SplitN(path, "/", 2)
	bucket := parts[0]
	key := ""
	if len(parts) == 2 {
		key = parts[1]
	}

	obj, ok, err := h.Access.GetObjectBySlug(r.Context(), models.ObjectKindS3, bucket)
	if err != nil || !ok {
		writeS3Error(w, http.StatusNotFound, "NoSuchBucket", "The specified bucket does not exist", "/"+bucket)
		return
	}

	q := r.URL.Query()
	switch {
	case key == "" && r.Method == http.MethodGet && q.Get("location") != "":
		writeXML(w, http.StatusOK, LocationConstraint{Xmlns: "http://s3.amazonaws.com/doc/2006-03-01/", Location: h.Region})
		return
	case key == "" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		if r.Method == http.MethodHead {
			h.headBucket(w, r, p, ac, obj)
			return
		}
		h.listObjects(w, r, p, ac, obj)
		return
	case key == "" && r.Method == http.MethodPut:
		writeS3Error(w, http.StatusForbidden, "AccessDenied", "create bucket via SynaMCPs data objects API", "/"+bucket)
		return
	case key == "" && r.Method == http.MethodDelete:
		writeS3Error(w, http.StatusForbidden, "AccessDenied", "delete bucket via SynaMCPs data objects API", "/"+bucket)
		return
	case key == "" && r.Method == http.MethodPost && q.Has("delete"):
		h.deleteObjects(w, r, p, ac, obj, body)
		return
	case r.Method == http.MethodPost && q.Has("uploads"):
		h.initiateMultipart(w, r, p, ac, obj, key)
		return
	case r.Method == http.MethodPut && q.Get("uploadId") != "" && q.Get("partNumber") != "":
		h.uploadPart(w, r, p, ac, obj, key, q.Get("uploadId"), q.Get("partNumber"), body)
		return
	case r.Method == http.MethodPost && q.Get("uploadId") != "":
		h.completeMultipart(w, r, p, ac, obj, key, q.Get("uploadId"), body)
		return
	case r.Method == http.MethodDelete && q.Get("uploadId") != "":
		h.abortMultipart(w, r, p, ac, obj, key, q.Get("uploadId"))
		return
	case r.Method == http.MethodPut:
		h.putObject(w, r, p, ac, obj, key, body)
		return
	case r.Method == http.MethodGet:
		h.getObject(w, r, p, ac, obj, key)
		return
	case r.Method == http.MethodHead:
		h.headObject(w, r, p, ac, obj, key)
		return
	case r.Method == http.MethodDelete:
		h.deleteObject(w, r, p, ac, obj, key)
		return
	default:
		writeS3Error(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed", r.URL.Path)
	}
}

func extractAccessKey(r *http.Request) string {
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "AWS4-HMAC-SHA256") {
		_, cred, _, _, ok := parseAuthorization(auth)
		if ok {
			return strings.Split(cred, "/")[0]
		}
	}
	if c := r.URL.Query().Get("X-Amz-Credential"); c != "" {
		return strings.Split(c, "/")[0]
	}
	return ""
}

func (h *Handler) open(ctx context.Context, p models.Principal, ac models.APIAccessContext, objectID, method string) (*policy.Scope, error) {
	return h.Opener.Open(ctx, p, ac, objectID, method)
}

func (h *Handler) listBuckets(w http.ResponseWriter, r *http.Request, p models.Principal, ac models.APIAccessContext) {
	objs, _, err := h.Access.AvailableObjects(r.Context(), p, ac.AccessToken, ac.AllowedObjects, models.ObjectKindS3)
	if err != nil {
		writeS3Error(w, http.StatusInternalServerError, "InternalError", err.Error(), "/")
		return
	}
	res := ListAllMyBucketsResult{
		Xmlns: "http://s3.amazonaws.com/doc/2006-03-01/",
		Owner: Owner{ID: models.SubjectKeyForPrincipal(p), DisplayName: models.SubjectKeyForPrincipal(p)},
	}
	for _, o := range objs {
		res.Buckets.Bucket = append(res.Buckets.Bucket, Bucket{Name: o.Slug, CreationDate: o.CreatedAt})
	}
	writeXML(w, http.StatusOK, res)
}

func (h *Handler) headBucket(w http.ResponseWriter, r *http.Request, p models.Principal, ac models.APIAccessContext, obj models.DataObject) {
	scope, err := h.open(r.Context(), p, ac, obj.ID, "list")
	if err != nil {
		writeS3Error(w, http.StatusForbidden, "AccessDenied", err.Error(), "/"+obj.Slug)
		return
	}
	_ = scope.Commit(r.Context())
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) listObjects(w http.ResponseWriter, r *http.Request, p models.Principal, ac models.APIAccessContext, obj models.DataObject) {
	scope, err := h.open(r.Context(), p, ac, obj.ID, "list")
	if err != nil {
		writeS3Error(w, http.StatusForbidden, "AccessDenied", err.Error(), "/"+obj.Slug)
		return
	}
	q := r.URL.Query()
	prefix := q.Get("prefix")
	delimiter := q.Get("delimiter")
	maxKeys, _ := strconv.Atoi(q.Get("max-keys"))
	if maxKeys <= 0 {
		maxKeys = 1000
	}
	marker := q.Get("marker")
	if q.Get("list-type") == "2" {
		if marker == "" {
			marker = q.Get("continuation-token")
		}
		if marker == "" {
			marker = q.Get("start-after")
		}
	}
	listed, err := h.Store.List(r.Context(), scope, prefix, delimiter, marker, maxKeys)
	if err != nil {
		writeS3Error(w, http.StatusInternalServerError, "InternalError", err.Error(), "/"+obj.Slug)
		return
	}
	if q.Get("list-type") == "2" {
		res := ListBucketResultV2{
			Xmlns: "http://s3.amazonaws.com/doc/2006-03-01/", Name: obj.Slug, Prefix: prefix,
			MaxKeys: maxKeys, Delimiter: delimiter, IsTruncated: listed.IsTruncated,
			NextContinuationToken: listed.NextToken, ContinuationToken: q.Get("continuation-token"),
			StartAfter: q.Get("start-after"),
		}
		for _, o := range listed.Objects {
			res.Contents = append(res.Contents, ObjectXML{
				Key: o.Key, LastModified: o.LastModified, ETag: quoteETag(o.ETag), Size: o.Size, StorageClass: "STANDARD",
			})
		}
		for _, cp := range listed.CommonPrefs {
			res.CommonPrefixes = append(res.CommonPrefixes, CommonPrefix{Prefix: cp})
		}
		res.KeyCount = len(res.Contents) + len(res.CommonPrefixes)
		writeXML(w, http.StatusOK, res)
		return
	}
	res := ListBucketResult{
		Xmlns: "http://s3.amazonaws.com/doc/2006-03-01/", Name: obj.Slug, Prefix: prefix,
		Marker: marker, MaxKeys: maxKeys, Delimiter: delimiter, IsTruncated: listed.IsTruncated, NextMarker: listed.NextToken,
	}
	for _, o := range listed.Objects {
		res.Contents = append(res.Contents, ObjectXML{
			Key: o.Key, LastModified: o.LastModified, ETag: quoteETag(o.ETag), Size: o.Size, StorageClass: "STANDARD",
		})
	}
	for _, cp := range listed.CommonPrefs {
		res.CommonPrefixes = append(res.CommonPrefixes, CommonPrefix{Prefix: cp})
	}
	writeXML(w, http.StatusOK, res)
}

func (h *Handler) putObject(w http.ResponseWriter, r *http.Request, p models.Principal, ac models.APIAccessContext, obj models.DataObject, key string, body []byte) {
	scope, err := h.open(r.Context(), p, ac, obj.ID, "put")
	if err != nil {
		writeS3Error(w, http.StatusForbidden, "AccessDenied", err.Error(), "/"+obj.Slug+"/"+key)
		return
	}
	ct := r.Header.Get("Content-Type")
	info, err := h.Store.Put(r.Context(), scope, key, body, ct)
	if err != nil {
		writeS3Error(w, http.StatusBadRequest, "InvalidRequest", err.Error(), "/"+obj.Slug+"/"+key)
		return
	}
	w.Header().Set("ETag", quoteETag(info.ETag))
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) getObject(w http.ResponseWriter, r *http.Request, p models.Principal, ac models.APIAccessContext, obj models.DataObject, key string) {
	scope, err := h.open(r.Context(), p, ac, obj.ID, "get")
	if err != nil {
		writeS3Error(w, http.StatusForbidden, "AccessDenied", err.Error(), "/"+obj.Slug+"/"+key)
		return
	}
	data, info, err := h.Store.Get(r.Context(), scope, key)
	if err == s3store.ErrNotFound {
		writeS3Error(w, http.StatusNotFound, "NoSuchKey", "The specified key does not exist", "/"+obj.Slug+"/"+key)
		return
	}
	if err != nil {
		writeS3Error(w, http.StatusInternalServerError, "InternalError", err.Error(), "/"+obj.Slug+"/"+key)
		return
	}
	if info.ContentType != "" {
		w.Header().Set("Content-Type", info.ContentType)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	w.Header().Set("ETag", quoteETag(info.ETag))
	w.Header().Set("Content-Length", strconv.FormatInt(int64(len(data)), 10))
	if !info.LastModified.IsZero() {
		w.Header().Set("Last-Modified", info.LastModified.UTC().Format(http.TimeFormat))
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (h *Handler) headObject(w http.ResponseWriter, r *http.Request, p models.Principal, ac models.APIAccessContext, obj models.DataObject, key string) {
	scope, err := h.open(r.Context(), p, ac, obj.ID, "stat")
	if err != nil {
		writeS3Error(w, http.StatusForbidden, "AccessDenied", err.Error(), "/"+obj.Slug+"/"+key)
		return
	}
	info, err := h.Store.Stat(r.Context(), scope, key)
	if err == s3store.ErrNotFound {
		writeS3Error(w, http.StatusNotFound, "NoSuchKey", "The specified key does not exist", "/"+obj.Slug+"/"+key)
		return
	}
	if err != nil {
		writeS3Error(w, http.StatusInternalServerError, "InternalError", err.Error(), "/"+obj.Slug+"/"+key)
		return
	}
	if info.ContentType != "" {
		w.Header().Set("Content-Type", info.ContentType)
	}
	w.Header().Set("ETag", quoteETag(info.ETag))
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size, 10))
	if !info.LastModified.IsZero() {
		w.Header().Set("Last-Modified", info.LastModified.UTC().Format(http.TimeFormat))
	}
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) deleteObject(w http.ResponseWriter, r *http.Request, p models.Principal, ac models.APIAccessContext, obj models.DataObject, key string) {
	scope, err := h.open(r.Context(), p, ac, obj.ID, "delete")
	if err != nil {
		writeS3Error(w, http.StatusForbidden, "AccessDenied", err.Error(), "/"+obj.Slug+"/"+key)
		return
	}
	if err := h.Store.Delete(r.Context(), scope, key); err != nil {
		writeS3Error(w, http.StatusInternalServerError, "InternalError", err.Error(), "/"+obj.Slug+"/"+key)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) deleteObjects(w http.ResponseWriter, r *http.Request, p models.Principal, ac models.APIAccessContext, obj models.DataObject, body []byte) {
	var req DeleteRequest
	if err := xml.Unmarshal(body, &req); err != nil {
		writeS3Error(w, http.StatusBadRequest, "MalformedXML", err.Error(), "/"+obj.Slug)
		return
	}
	res := DeleteResult{Xmlns: "http://s3.amazonaws.com/doc/2006-03-01/"}
	for _, o := range req.Object {
		scope, err := h.open(r.Context(), p, ac, obj.ID, "delete")
		if err != nil {
			res.Error = append(res.Error, DeleteError{Key: o.Key, Code: "AccessDenied", Message: err.Error()})
			continue
		}
		if err := h.Store.Delete(r.Context(), scope, o.Key); err != nil {
			res.Error = append(res.Error, DeleteError{Key: o.Key, Code: "InternalError", Message: err.Error()})
		} else if !req.Quiet {
			res.Deleted = append(res.Deleted, DeletedObject{Key: o.Key})
		}
	}
	writeXML(w, http.StatusOK, res)
}

func (h *Handler) initiateMultipart(w http.ResponseWriter, r *http.Request, p models.Principal, ac models.APIAccessContext, obj models.DataObject, key string) {
	scope, err := h.open(r.Context(), p, ac, obj.ID, "put")
	if err != nil {
		writeS3Error(w, http.StatusForbidden, "AccessDenied", err.Error(), "/"+obj.Slug+"/"+key)
		return
	}
	uploadID := randomUploadID()
	metaKey := strings.TrimPrefix(h.Store.MultipartMetaPrefix(scope, uploadID), scope.Object.S3Prefix) + "meta"
	_ = metaKey
	_, err = h.Store.Put(r.Context(), scope, ".multipart/"+uploadID+"/meta", []byte(key), "text/plain")
	if err != nil {
		writeS3Error(w, http.StatusInternalServerError, "InternalError", err.Error(), "/"+obj.Slug+"/"+key)
		return
	}
	writeXML(w, http.StatusOK, InitiateMultipartUploadResult{
		Xmlns: "http://s3.amazonaws.com/doc/2006-03-01/", Bucket: obj.Slug, Key: key, UploadID: uploadID,
	})
}

func (h *Handler) uploadPart(w http.ResponseWriter, r *http.Request, p models.Principal, ac models.APIAccessContext, obj models.DataObject, key, uploadID, partNumber string, body []byte) {
	scope, err := h.open(r.Context(), p, ac, obj.ID, "put")
	if err != nil {
		writeS3Error(w, http.StatusForbidden, "AccessDenied", err.Error(), "/"+obj.Slug+"/"+key)
		return
	}
	pn, _ := strconv.Atoi(partNumber)
	partKey := ".multipart/" + uploadID + "/" + strconv.Itoa(pn)
	info, err := h.Store.Put(r.Context(), scope, partKey, body, "application/octet-stream")
	if err != nil {
		writeS3Error(w, http.StatusInternalServerError, "InternalError", err.Error(), "/"+obj.Slug+"/"+key)
		return
	}
	w.Header().Set("ETag", quoteETag(info.ETag))
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) completeMultipart(w http.ResponseWriter, r *http.Request, p models.Principal, ac models.APIAccessContext, obj models.DataObject, key, uploadID string, body []byte) {
	var req CompleteMultipartUpload
	if err := xml.Unmarshal(body, &req); err != nil {
		writeS3Error(w, http.StatusBadRequest, "MalformedXML", err.Error(), "/"+obj.Slug+"/"+key)
		return
	}
	scope, err := h.open(r.Context(), p, ac, obj.ID, "put")
	if err != nil {
		writeS3Error(w, http.StatusForbidden, "AccessDenied", err.Error(), "/"+obj.Slug+"/"+key)
		return
	}
	parts := make([]string, 0, len(req.Part))
	prefix := scope.Object.S3Prefix
	for _, part := range req.Part {
		rel := ".multipart/" + uploadID + "/" + strconv.Itoa(part.PartNumber)
		parts = append(parts, prefix+rel)
	}
	if err := h.Store.Blob().Compose(r.Context(), prefix+key, parts); err != nil {
		writeS3Error(w, http.StatusInternalServerError, "InternalError", err.Error(), "/"+obj.Slug+"/"+key)
		return
	}
	_ = h.Store.Delete(r.Context(), scope, ".multipart/"+uploadID+"/meta")
	sum := sha256.Sum256(body)
	etag := hex.EncodeToString(sum[:8])
	writeXML(w, http.StatusOK, CompleteMultipartUploadResult{
		Xmlns: "http://s3.amazonaws.com/doc/2006-03-01/", Bucket: obj.Slug, Key: key, ETag: quoteETag(etag),
		Location: "/s3/" + obj.Slug + "/" + key,
	})
}

func (h *Handler) abortMultipart(w http.ResponseWriter, r *http.Request, p models.Principal, ac models.APIAccessContext, obj models.DataObject, key, uploadID string) {
	scope, err := h.open(r.Context(), p, ac, obj.ID, "delete")
	if err != nil {
		writeS3Error(w, http.StatusForbidden, "AccessDenied", err.Error(), "/"+obj.Slug+"/"+key)
		return
	}
	listed, err := h.Store.List(r.Context(), scope, ".multipart/"+uploadID+"/", "", "", 10000)
	if err == nil {
		for _, o := range listed.Objects {
			_ = h.Store.Delete(r.Context(), scope, o.Key)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func quoteETag(etag string) string {
	etag = strings.Trim(etag, `"`)
	if etag == "" {
		return `""`
	}
	return `"` + etag + `"`
}

func randomUploadID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// decodeAWSChunked unwraps aws-chunked streaming bodies used by aws cli uploads.
func decodeAWSChunked(raw []byte) ([]byte, error) {
	var out bytes.Buffer
	rest := raw
	for {
		idx := bytes.IndexByte(rest, '\n')
		if idx < 0 {
			break
		}
		line := string(bytes.TrimSpace(rest[:idx]))
		rest = rest[idx+1:]
		// size;chunk-signature=...
		sizePart := line
		if i := strings.IndexByte(line, ';'); i >= 0 {
			sizePart = line[:i]
		}
		n, err := strconv.ParseInt(sizePart, 16, 64)
		if err != nil {
			return nil, err
		}
		if n == 0 {
			break
		}
		if int64(len(rest)) < n {
			return nil, io.ErrUnexpectedEOF
		}
		out.Write(rest[:n])
		rest = rest[n:]
		// trailing CRLF
		rest = bytes.TrimPrefix(rest, []byte("\r\n"))
		rest = bytes.TrimPrefix(rest, []byte("\n"))
	}
	return out.Bytes(), nil
}
