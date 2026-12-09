# API Guide

## Auth Modes

- `cookieAuth`: web UI session (`session_id` cookie)
- `bearerAuth`: `Authorization: Bearer <access-token>`

## Data Objects

First-class typed stores (siblings of knowledge storage). Create via `POST /api/objects`.
Invoke methods via `POST /api/{kind}/{objectId}/{method}` (same names as MCP `{kind}_{method}`).

| Kind | Methods |
|------|---------|
| storage | search, get, save, delete (via `/api/knowledge`) |
| variable | set, get |
| counter | set, get, increase, decrease |
| table | query |
| queue | enqueue, dequeue, peek, size |
| bus | produce, consume, subscribe (SSE) |
| securebus | policy, publish, attest, verify, consume, subscribe, keys (signed; see [securebus-envelope.md](securebus-envelope.md)) |
| schedule | set, get, list; wait on `GET /api/schedule/{id}/wait` |
| log | add, tail (`config.rotate_after` editable via `PATCH /api/objects/{id}`) |
| git | init, clone, add, commit, status, log, diff, branch, checkout, fetch, pull, push, tag, show, remote; smart HTTP at `/git/{objectId}/` |
| s3 | list, stat, put, get, delete (JSON/MCP); path-style S3 API at `/s3/{slug}/…` with AWS SigV4 |

Catalog and ACL:

- `GET /api/objects?kind=`
- `POST /api/objects` body `{kind,slug,name,backend,config}`
- `GET|PATCH|DELETE /api/objects/{id}`
- `GET|PUT /api/objects/{id}/acl`
- `GET|PUT /api/objects/{id}/policy` (securebus JSON policy; `PUT` requires owner/admin)

Agent keys (client custody):

- `POST /api/agent-keys/challenge`
- `POST /api/agent-keys` (proof-of-possession register)
- `GET /api/agent-keys`
- `DELETE /api/agent-keys/{id}`
- Public JWKS for policy signatures: `GET /.well-known/synamcps-keys`

Optional backends: queue `backend=rabbitmq` (`queue.rabbitmq.url`), bus `backend=kafka` (`bus.kafka.brokers`). Compose profiles `rabbitmq` and `kafka`.

### S3 virtual buckets

Create a data object with `kind: s3` (slug becomes the client-visible bucket name). Objects are stored in the configured external S3 bucket under `{server.name}/{slug}/…` (see `s3.key_prefix` / `SYNA_SERVER_NAME`).

Path-style S3 endpoint (aws cli / boto3 / MinIO clients):

- Base URL: `{public_base_url}/s3`
- Auth: AWS Signature Version 4 with keys from `POST /api/s3-credentials` (secret shown once)
- Region: `s3.api_region` (default `us-east-1`)
- Create/DeleteBucket via S3 API are denied; manage buckets as SynaMCPs data objects

```bash
aws s3 ls s3://my-bucket --endpoint-url "$PUBLIC_BASE_URL/s3" --region us-east-1
aws s3 cp ./file.pdf s3://my-bucket/docs/file.pdf --endpoint-url "$PUBLIC_BASE_URL/s3" --region us-east-1
```

JSON helpers for MCP/admin: `POST /api/s3/{objectId}/{list|stat|put|get|delete}`.

## Knowledge Endpoints

- `GET /api/knowledge`
- `GET /api/knowledge/{docId}`
- `POST /api/knowledge`
- `POST /api/admin/knowledge` (web admin create path, defaults `source=admin`)
- `POST /api/knowledge/search`
- `DELETE /api/knowledge/{docId}`

## Agent Chat Endpoints

- `GET /api/agent/conversations`
- `POST /api/agent/conversations`
- `GET /api/agent/conversations/{id}/messages`
- `POST /api/agent/conversations/{id}/messages`

`POST /api/agent/conversations` accepts `title` and `datasetStorageIds`. The
dataset list is validated against the caller's current readable storages. If it
is omitted, the agent uses all readable storages for that caller.

`POST /api/agent/conversations/{id}/messages` streams an SSE response with:

- `conversation`: updated conversation metadata
- `documents`: document references used as RAG context
- `saved_memory`: document reference when the user asks the agent to remember something
- `message`: persisted assistant message
- `done`: terminal event

The agent searches and saves knowledge through the existing knowledge service,
so ACL, token scopes, and document visibility are enforced exactly as they are
for REST and MCP knowledge tools.

## Source Metadata

- `source`: optional source type
  - default by channel: `mcp`, `api`, `admin`
- `sourceUrl`: optional source URL
- filtering:
  - `source`: exact match only
  - `sourceUrl`: exact + optional partial (controlled by `search.filters.source_url.allow_partial_match`)

## Example: Create

```bash
curl -X POST http://localhost:8080/api/knowledge \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "title":"Runbook",
    "text":"Long knowledge text...",
    "mimeType":"text/plain",
    "visibility":"personal",
    "source":"api",
    "sourceUrl":"https://docs.example.com/runbook"
  }'
```

## Visibility

Read access to a storage is necessary but not sufficient. Per-document `visibility`
is also enforced on `GET /api/knowledge`, `GET /api/knowledge/{docId}` and
`POST /api/knowledge/search`:

- `public` — visible to anyone who can read the storage
- `personal` — visible only to the document owner
- `group` — visible to the owner or members of the document's groups

Listing is paginated server-side: `total`/`hasNext` already account for these
filters.

## Error Codes

- `401` unauthorized
- `403` forbidden (insufficient storage/document permission, or visibility)
- `404` not found
- `409` conflict
- `413` request body exceeds `limits.max_upload_bytes`
- `422` validation error
- `429` rate limit exceeded (per-token limits, applies to the REST API too)
