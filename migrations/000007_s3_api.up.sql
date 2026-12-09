-- S3 API credentials for SigV4 (secret stored encrypted; shown once at creation).
CREATE TABLE s3_api_credentials (
  access_key_id TEXT PRIMARY KEY,
  subject_key TEXT NOT NULL,
  secret_ciphertext BYTEA NOT NULL,
  secret_nonce BYTEA NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  revoked_at TIMESTAMPTZ
);

CREATE INDEX idx_s3_api_credentials_subject ON s3_api_credentials (subject_key);
