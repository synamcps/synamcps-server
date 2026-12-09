package s3api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/synamcps/synamcps-server/internal/secrets"
)

var ErrCredentialNotFound = errors.New("s3 credential not found")

type Credential struct {
	AccessKeyID     string     `json:"accessKeyId"`
	SubjectKey      string     `json:"subjectKey"`
	Name            string     `json:"name"`
	SecretAccessKey string     `json:"secretAccessKey,omitempty"` // only set on create
	CreatedAt       time.Time  `json:"createdAt"`
	RevokedAt       *time.Time `json:"revokedAt,omitempty"`
}

type CredStore struct {
	mu     sync.RWMutex
	mem    map[string]storedCred
	pool   *pgxpool.Pool
	cipher *secrets.Cipher
}

type storedCred struct {
	AccessKeyID string
	SubjectKey  string
	Name        string
	Secret      string
	CreatedAt   time.Time
	RevokedAt   *time.Time
}

func NewCredStore(pool *pgxpool.Pool, cipher *secrets.Cipher) *CredStore {
	return &CredStore{
		mem:    map[string]storedCred{},
		pool:   pool,
		cipher: cipher,
	}
}

func (s *CredStore) Create(ctx context.Context, subjectKey, name string) (Credential, error) {
	if s.cipher == nil {
		return Credential{}, secrets.ErrCipherNotSet
	}
	ak := "AKIA" + randomHex(16)
	sk := randomHex(40)
	ct, nonce, err := s.cipher.Encrypt(sk)
	if err != nil {
		return Credential{}, err
	}
	now := time.Now().UTC()
	if s.pool == nil {
		s.mu.Lock()
		s.mem[ak] = storedCred{AccessKeyID: ak, SubjectKey: subjectKey, Name: name, Secret: sk, CreatedAt: now}
		s.mu.Unlock()
		return Credential{AccessKeyID: ak, SubjectKey: subjectKey, Name: name, SecretAccessKey: sk, CreatedAt: now}, nil
	}
	_, err = s.pool.Exec(ctx, `INSERT INTO s3_api_credentials (access_key_id, subject_key, secret_ciphertext, secret_nonce, name, created_at)
VALUES ($1,$2,$3,$4,$5,$6)`, ak, subjectKey, ct, nonce, name, now)
	if err != nil {
		return Credential{}, err
	}
	return Credential{AccessKeyID: ak, SubjectKey: subjectKey, Name: name, SecretAccessKey: sk, CreatedAt: now}, nil
}

func (s *CredStore) GetSecret(ctx context.Context, accessKeyID string) (storedCred, error) {
	if s.pool == nil {
		s.mu.RLock()
		defer s.mu.RUnlock()
		c, ok := s.mem[accessKeyID]
		if !ok || c.RevokedAt != nil {
			return storedCred{}, ErrCredentialNotFound
		}
		return c, nil
	}
	var c storedCred
	var ct, nonce []byte
	var revoked *time.Time
	err := s.pool.QueryRow(ctx, `SELECT access_key_id, subject_key, name, secret_ciphertext, secret_nonce, created_at, revoked_at
FROM s3_api_credentials WHERE access_key_id=$1`, accessKeyID).Scan(
		&c.AccessKeyID, &c.SubjectKey, &c.Name, &ct, &nonce, &c.CreatedAt, &revoked)
	if err == pgx.ErrNoRows {
		return storedCred{}, ErrCredentialNotFound
	}
	if err != nil {
		return storedCred{}, err
	}
	if revoked != nil {
		return storedCred{}, ErrCredentialNotFound
	}
	secret, err := s.cipher.Decrypt(ct, nonce)
	if err != nil {
		return storedCred{}, err
	}
	c.Secret = secret
	c.RevokedAt = revoked
	return c, nil
}

func (s *CredStore) List(ctx context.Context, subjectKey string) ([]Credential, error) {
	out := []Credential{}
	if s.pool == nil {
		s.mu.RLock()
		defer s.mu.RUnlock()
		for _, c := range s.mem {
			if c.SubjectKey == subjectKey {
				out = append(out, Credential{AccessKeyID: c.AccessKeyID, SubjectKey: c.SubjectKey, Name: c.Name, CreatedAt: c.CreatedAt, RevokedAt: c.RevokedAt})
			}
		}
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT access_key_id, subject_key, name, created_at, revoked_at FROM s3_api_credentials WHERE subject_key=$1 ORDER BY created_at DESC`, subjectKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c Credential
		if err := rows.Scan(&c.AccessKeyID, &c.SubjectKey, &c.Name, &c.CreatedAt, &c.RevokedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *CredStore) Revoke(ctx context.Context, accessKeyID, subjectKey string) error {
	now := time.Now().UTC()
	if s.pool == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		c, ok := s.mem[accessKeyID]
		if !ok || c.SubjectKey != subjectKey {
			return ErrCredentialNotFound
		}
		c.RevokedAt = &now
		s.mem[accessKeyID] = c
		return nil
	}
	tag, err := s.pool.Exec(ctx, `UPDATE s3_api_credentials SET revoked_at=$1 WHERE access_key_id=$2 AND subject_key=$3 AND revoked_at IS NULL`, now, accessKeyID, subjectKey)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrCredentialNotFound
	}
	return nil
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
