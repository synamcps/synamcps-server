package s3store

import (
	"context"
	"testing"

	"github.com/synamcps/synamcps-server/internal/config"
	"github.com/synamcps/synamcps-server/internal/models"
	"github.com/synamcps/synamcps-server/internal/policy"
	"github.com/synamcps/synamcps-server/internal/storage/blob"
)

func TestNormalizeKey(t *testing.T) {
	if _, err := NormalizeKey("../x"); err == nil {
		t.Fatal("expected error")
	}
	got, err := NormalizeKey("/a/b")
	if err != nil || got != "a/b" {
		t.Fatalf("got %q %v", got, err)
	}
}

func TestPutGetList(t *testing.T) {
	b, err := blob.NewStore(config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(b)
	scope := &policy.Scope{
		Object: models.DataObject{
			ID: "1", Kind: models.ObjectKindS3, Slug: "invoices", S3Prefix: "synamcps/invoices/",
		},
		Method: "put",
	}
	// memory scopes need mem flag for Commit no-op with nil tx — Scope.Commit handles nil tx
	ctx := context.Background()
	info, err := svc.Put(ctx, scope, "2026/report.pdf", []byte("hello"), "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	if info.Size != 5 {
		t.Fatalf("size %d", info.Size)
	}
	scope.Method = "get"
	data, _, err := svc.Get(ctx, scope, "2026/report.pdf")
	if err != nil || string(data) != "hello" {
		t.Fatalf("get: %q %v", data, err)
	}
	scope.Method = "list"
	listed, err := svc.List(ctx, scope, "", "", "", 100)
	if err != nil || len(listed.Objects) != 1 || listed.Objects[0].Key != "2026/report.pdf" {
		t.Fatalf("list: %+v %v", listed, err)
	}
}
