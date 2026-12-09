package config

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Server        ServerConfig        `yaml:"server"`
	Transport     TransportConfig     `yaml:"transport"`
	Web           WebConfig           `yaml:"web"`
	OAuth         OAuthConfig         `yaml:"oauth"`
	OAuthAS       OAuthASConfig       `yaml:"oauth_as"`
	Teleport      TeleportConfig      `yaml:"teleport"`
	Redis         RedisConfig         `yaml:"redis"`
	S3            S3Config            `yaml:"s3"`
	Embedding     ModelConfig         `yaml:"embedding"`
	Summarization ModelConfig         `yaml:"summarization"`
	VectorBackend VectorBackendConfig `yaml:"vector_backend"`
	Metadata      MetadataConfig      `yaml:"metadata_catalog"`
	Chunking      ChunkingConfig      `yaml:"chunking"`
	Limits        LimitsConfig        `yaml:"limits"`
	API           APIConfig           `yaml:"api"`
	Search        SearchConfig        `yaml:"search"`
	Usage         UsageConfig         `yaml:"usage"`
	MCPProxy      MCPProxyConfig      `yaml:"mcp_proxy"`
	Agent         AgentConfig         `yaml:"agent"`
	Queue         QueueConfig         `yaml:"queue"`
	Bus           BusConfig           `yaml:"bus"`
	SecureBus     SecureBusConfig     `yaml:"securebus"`
}

type QueueConfig struct {
	RabbitMQ RabbitMQConfig `yaml:"rabbitmq"`
}

type RabbitMQConfig struct {
	URL string `yaml:"url"`
}

type BusConfig struct {
	Kafka KafkaConfig `yaml:"kafka"`
}

type KafkaConfig struct {
	Brokers []string `yaml:"brokers"`
}

type SecureBusConfig struct {
	PolicySigningKeyEnvRef string `yaml:"policy_signing_key_env_ref"`
	PolicyGraceSeconds     int    `yaml:"policy_grace_seconds"`
}

func (c Config) SecureBusPolicySigningKey() string {
	return resolveSecret(c.SecureBus.PolicySigningKeyEnvRef)
}

type OAuthASConfig struct {
	Enabled                     bool     `yaml:"enabled"`
	PublicBaseURL               string   `yaml:"public_base_url"`
	AuthorizationCodeTTLSeconds int      `yaml:"authorization_code_ttl_seconds"`
	AccessTokenTTLHours         int      `yaml:"access_token_ttl_hours"`
	RefreshTokenTTLHours        int      `yaml:"refresh_token_ttl_hours"`
	DefaultTokenMode            string   `yaml:"default_token_mode"`
	AllowedRedirectURIPatterns  []string `yaml:"allowed_redirect_uri_patterns"`
}

type AgentConfig struct {
	Enabled                 bool     `yaml:"enabled"`
	Provider                string   `yaml:"provider"`
	Model                   string   `yaml:"model"`
	API                     string   `yaml:"api"`
	APIKeyEnvRef            string   `yaml:"api_key_env_ref"`
	SystemPrompt            string   `yaml:"system_prompt"`
	MaxConversationMessages int      `yaml:"max_conversation_messages"`
	MaxContextDocuments     int      `yaml:"max_context_documents"`
	MaxContextChars         int      `yaml:"max_context_chars"`
	MaxResponseTokens       int      `yaml:"max_response_tokens"`
	AllowedTools            []string `yaml:"allowed_tools"`
	ConversationTTLHours    int      `yaml:"conversation_ttl_hours"`
}

func (c Config) AgentAPIKey() string {
	return resolveSecret(c.Agent.APIKeyEnvRef)
}

type MCPProxyConfig struct {
	Enabled                    bool   `yaml:"enabled"`
	SecretsEncryptionKeyEnvRef string `yaml:"secrets_encryption_key_env_ref"`
	SessionIdleTimeoutSeconds  int    `yaml:"session_idle_timeout_seconds"`
	ConnectTimeoutSeconds      int    `yaml:"connect_timeout_seconds"`
	CallTimeoutSeconds         int    `yaml:"call_timeout_seconds"`
}

func (c Config) MCPProxySecretsKey() string {
	return resolveSecret(c.MCPProxy.SecretsEncryptionKeyEnvRef)
}

type ServerConfig struct {
	ListenAddr    string `yaml:"listen_addr"`
	PublicBaseURL string `yaml:"public_base_url"`
	// Name identifies this SynaMCPs instance in S3 object prefixes (env SYNA_SERVER_NAME).
	Name    string `yaml:"name"`
	DevMode bool   `yaml:"dev_mode"`
}

type TransportConfig struct {
	StreamableHTTP bool `yaml:"streamable_http"`
	LegacySSE      bool `yaml:"legacy_sse"`
}

type WebConfig struct {
	EnableUI bool               `yaml:"enable_ui"`
	UserUI   UserUIConfig       `yaml:"user_ui"`
	Admin    DefaultAdminConfig `yaml:"default_admin"`
}

type UserUIConfig struct {
	Enabled bool `yaml:"enabled"`
}

type DefaultAdminConfig struct {
	Enabled         bool   `yaml:"enabled"`
	Username        string `yaml:"username"`
	PasswordEnvRef  string `yaml:"password_env_ref"`
	SessionTTLHours int    `yaml:"session_ttl_hours"`
}

type OAuthConfig struct {
	Providers     []ProviderConfig `yaml:"providers"`
	GoogleDomains []string         `yaml:"google_allowed_domains"`
}

type ProviderConfig struct {
	Name               string `yaml:"name"`
	Issuer             string `yaml:"issuer"`
	Audience           string `yaml:"audience"`
	JWKSURL            string `yaml:"jwks_url"`
	ClientID           string `yaml:"client_id"`
	ClientSecretEnvRef string `yaml:"client_secret_env_ref"`
}

func (p ProviderConfig) ClientSecret() string {
	return resolveSecret(p.ClientSecretEnvRef)
}

type TeleportConfig struct {
	Enabled  bool   `yaml:"enabled"`
	Issuer   string `yaml:"issuer"`
	Audience string `yaml:"audience"`
}

type RedisConfig struct {
	Addr      string `yaml:"addr"`
	Password  string `yaml:"password"`
	DB        int    `yaml:"db"`
	KeyPrefix string `yaml:"key_prefix"`
	TTLHours  int    `yaml:"ttl_hours"`
}

type S3Config struct {
	Endpoint        string `yaml:"endpoint"`
	Bucket          string `yaml:"bucket"`
	// KeyPrefix is prepended to every object key (e.g. "myserver/" when many
	// tenants share one bucket). Trailing slash is normalized at use sites.
	KeyPrefix string `yaml:"key_prefix"`
	// APIRegion is the SigV4 region advertised by the path-style S3 API (default us-east-1).
	APIRegion string `yaml:"api_region"`
	// CredentialsKeyEnvRef encrypts S3 API secret access keys at rest (32-byte key).
	CredentialsKeyEnvRef string `yaml:"credentials_key_env_ref"`
	LargeDocBytes        int64  `yaml:"large_document_threshold_bytes"`
	AccessKeyEnvRef      string `yaml:"access_key_env_ref"`
	SecretKeyEnvRef      string `yaml:"secret_key_env_ref"`
	UseSSL               bool   `yaml:"use_ssl"`
}

func (c Config) S3APICredentialsKey() string {
	return resolveSecret(c.S3.CredentialsKeyEnvRef)
}

type ModelConfig struct {
	Provider        string `yaml:"provider"`
	Model           string `yaml:"model"`
	API             string `yaml:"api"`
	APIKeyEnvRef    string `yaml:"api_key_env_ref"`
	MaxInputTokens  int    `yaml:"max_input_tokens"`
	MaxOutputTokens int    `yaml:"max_output_tokens"`
}

type VectorBackendConfig struct {
	Active           string `yaml:"active"`
	QdrantURL        string `yaml:"qdrant_url"`
	QdrantCollection string `yaml:"qdrant_collection"`
}

type MetadataConfig struct {
	Driver       string `yaml:"driver"`
	DSN          string `yaml:"dsn"`
	PoolMaxConns int32  `yaml:"pool_max_conns"`
	PoolMinConns int32  `yaml:"pool_min_conns"`
}

type ChunkingConfig struct {
	ChunkSize int `yaml:"chunk_size"`
	Overlap   int `yaml:"overlap"`
}

type LimitsConfig struct {
	MaxUploadBytes int64 `yaml:"max_upload_bytes"`
}

type APIConfig struct {
	Scopes           []string `yaml:"scopes"`
	AllowedOrigins   []string `yaml:"allowed_origins"`
	TrustedProxyCIDR []string `yaml:"trusted_proxy_cidrs"`
}

type UsageConfig struct {
	Enabled          bool                 `yaml:"enabled"`
	RedisTimeSeries  bool                 `yaml:"redis_timeseries"`
	RetentionHours   int                  `yaml:"retention_hours"`
	DefaultRateLimit RateLimitConfig      `yaml:"default_rate_limit"`
	Exporters        UsageExportersConfig `yaml:"exporters"`
}

type RateLimitConfig struct {
	RequestsPerMinute int `yaml:"requests_per_minute"`
	RequestsPerHour   int `yaml:"requests_per_hour"`
	RequestsPerDay    int `yaml:"requests_per_day"`
	Burst             int `yaml:"burst"`
}

type UsageExportersConfig struct {
	Prometheus      PrometheusExporterConfig      `yaml:"prometheus"`
	VictoriaMetrics VictoriaMetricsExporterConfig `yaml:"victoriametrics"`
}

type PrometheusExporterConfig struct {
	Enabled bool `yaml:"enabled"`
}

type VictoriaMetricsExporterConfig struct {
	Enabled         bool   `yaml:"enabled"`
	RemoteWriteURL  string `yaml:"remote_write_url"`
	IntervalSeconds int    `yaml:"interval_seconds"`
}

func (c Config) AccessKey() string {
	return resolveSecret(c.S3.AccessKeyEnvRef)
}

func (c Config) SecretKey() string {
	return resolveSecret(c.S3.SecretKeyEnvRef)
}

func (c Config) EmbeddingAPIKey() string {
	return resolveSecret(c.Embedding.APIKeyEnvRef)
}

func (c Config) SummarizationAPIKey() string {
	return resolveSecret(c.Summarization.APIKeyEnvRef)
}

func (c Config) DefaultAdminPassword() string {
	return resolveSecret(c.Web.Admin.PasswordEnvRef)
}

type SearchConfig struct {
	Filters SearchFilterConfig `yaml:"filters"`
}

type SearchFilterConfig struct {
	SourceURL SourceURLFilterConfig `yaml:"source_url"`
}

type SourceURLFilterConfig struct {
	AllowPartialMatch bool `yaml:"allow_partial_match"`
}

func Load(path string) (Config, error) {
	loadDotEnvCandidates(path)

	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}

	var cfg Config
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config: %w", err)
	}

	applyEnvOverrides(&cfg)

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// applyEnvOverrides lets the control plane (and other orchestrators) inject
// runtime settings without rebuilding the image config file.
// Precedence for DSN: METADATA_CATALOG_DSN, then DATABASE_URL, then yaml.
// S3_* env vars override yaml when present (S3_ENDPOINT may be "" to disable).
// SYNAMCP_EMBEDDING_* / SYNAMCP_SUMMARIZATION_* / SYNAMCP_AGENT_* override LLM roles.
func applyEnvOverrides(cfg *Config) {
	if v := strings.TrimSpace(os.Getenv("METADATA_CATALOG_DSN")); v != "" {
		cfg.Metadata.DSN = v
	} else if v := strings.TrimSpace(os.Getenv("DATABASE_URL")); v != "" {
		cfg.Metadata.DSN = v
	} else {
		cfg.Metadata.DSN = resolveSecret(cfg.Metadata.DSN)
	}

	if _, ok := os.LookupEnv("S3_ENDPOINT"); ok {
		cfg.S3.Endpoint = strings.TrimSpace(os.Getenv("S3_ENDPOINT"))
	}
	if v := strings.TrimSpace(os.Getenv("S3_BUCKET")); v != "" {
		cfg.S3.Bucket = v
	}
	if _, ok := os.LookupEnv("S3_KEY_PREFIX"); ok {
		cfg.S3.KeyPrefix = strings.TrimSpace(os.Getenv("S3_KEY_PREFIX"))
	}
	if v := strings.TrimSpace(os.Getenv("S3_USE_SSL")); v != "" {
		cfg.S3.UseSSL = parseEnvBool(v)
	}
	if v := strings.TrimSpace(os.Getenv("S3_ACCESS_KEY")); v != "" {
		cfg.S3.AccessKeyEnvRef = "env:S3_ACCESS_KEY"
	}
	if v := strings.TrimSpace(os.Getenv("S3_SECRET_KEY")); v != "" {
		cfg.S3.SecretKeyEnvRef = "env:S3_SECRET_KEY"
	}
	if v := strings.TrimSpace(os.Getenv("S3_API_REGION")); v != "" {
		cfg.S3.APIRegion = v
	}
	if v := strings.TrimSpace(os.Getenv("S3_API_CREDENTIALS_KEY")); v != "" {
		cfg.S3.CredentialsKeyEnvRef = "env:S3_API_CREDENTIALS_KEY"
	}
	if v := strings.TrimSpace(os.Getenv("SYNA_SERVER_NAME")); v != "" {
		cfg.Server.Name = v
	}

	applyModelEnvOverrides(&cfg.Embedding, "SYNAMCP_EMBEDDING")
	applyModelEnvOverrides(&cfg.Summarization, "SYNAMCP_SUMMARIZATION")
	applyAgentEnvOverrides(&cfg.Agent)

	if v := publicBaseURLFromEnv(); v != "" {
		cfg.Server.PublicBaseURL = v
		// Example configs set oauth_as.public_base_url to localhost; override both.
		cfg.OAuthAS.PublicBaseURL = v
	}

	applyRedisEnvOverrides(&cfg.Redis)
}

func applyRedisEnvOverrides(r *RedisConfig) {
	if v := strings.TrimSpace(os.Getenv("REDIS_ADDR")); v != "" {
		r.Addr = v
	}
	if _, ok := os.LookupEnv("REDIS_PASSWORD"); ok {
		r.Password = os.Getenv("REDIS_PASSWORD")
	}
	if v := strings.TrimSpace(os.Getenv("REDIS_DB")); v != "" {
		if n, err := parseEnvInt(v); err == nil {
			r.DB = n
		}
	}
	if v := strings.TrimSpace(os.Getenv("REDIS_KEY_PREFIX")); v != "" {
		r.KeyPrefix = v
	}
	if v := strings.TrimSpace(os.Getenv("REDIS_TTL_HOURS")); v != "" {
		if n, err := parseEnvInt(v); err == nil {
			r.TTLHours = n
		}
	}
}

func publicBaseURLFromEnv() string {
	for _, key := range []string{"PUBLIC_BASE_URL", "SYNAMCP_PUBLIC_BASE_URL"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return strings.TrimRight(v, "/")
		}
	}
	return ""
}

func applyModelEnvOverrides(m *ModelConfig, prefix string) {
	if v := strings.TrimSpace(os.Getenv(prefix + "_PROVIDER")); v != "" {
		m.Provider = v
	}
	if v := strings.TrimSpace(os.Getenv(prefix + "_MODEL")); v != "" {
		m.Model = v
	}
	if v := strings.TrimSpace(os.Getenv(prefix + "_ENDPOINT")); v != "" {
		m.API = v
	}
	if v := strings.TrimSpace(os.Getenv(prefix + "_API_KEY_ENV")); v != "" {
		m.APIKeyEnvRef = "env:" + strings.TrimPrefix(v, "env:")
	}
	if v := strings.TrimSpace(os.Getenv(prefix + "_MAX_INPUT_TOKENS")); v != "" {
		if n, err := parseEnvInt(v); err == nil {
			m.MaxInputTokens = n
		}
	}
	if v := strings.TrimSpace(os.Getenv(prefix + "_MAX_OUTPUT_TOKENS")); v != "" {
		if n, err := parseEnvInt(v); err == nil {
			m.MaxOutputTokens = n
		}
	}
}

func applyAgentEnvOverrides(a *AgentConfig) {
	if v := strings.TrimSpace(os.Getenv("SYNAMCP_AGENT_PROVIDER")); v != "" {
		a.Provider = v
		// Control-plane agent configs are real chat models; enable agent when set.
		a.Enabled = true
	}
	if v := strings.TrimSpace(os.Getenv("SYNAMCP_AGENT_MODEL")); v != "" {
		a.Model = v
		a.Enabled = true
	}
	if v := strings.TrimSpace(os.Getenv("SYNAMCP_AGENT_ENDPOINT")); v != "" {
		a.API = v
	}
	if v := strings.TrimSpace(os.Getenv("SYNAMCP_AGENT_API_KEY_ENV")); v != "" {
		a.APIKeyEnvRef = "env:" + strings.TrimPrefix(v, "env:")
	}
	if v := strings.TrimSpace(os.Getenv("SYNAMCP_AGENT_MAX_OUTPUT_TOKENS")); v != "" {
		if n, err := parseEnvInt(v); err == nil {
			a.MaxResponseTokens = n
		}
	}
}

func parseEnvBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func parseEnvInt(v string) (int, error) {
	return strconv.Atoi(strings.TrimSpace(v))
}

func (c *Config) Validate() error {
	if c.Server.ListenAddr == "" {
		return errors.New("server.listen_addr is required")
	}
	if c.Chunking.ChunkSize <= 0 {
		return errors.New("chunking.chunk_size must be > 0")
	}
	if c.Summarization.Model == "" {
		return errors.New("summarization.model is required")
	}
	if c.Embedding.Model == "" {
		return errors.New("embedding.model is required")
	}
	if c.Redis.TTLHours <= 0 {
		c.Redis.TTLHours = 24
	}
	if c.Redis.KeyPrefix == "" {
		c.Redis.KeyPrefix = "syna"
	}
	if c.S3.APIRegion == "" {
		c.S3.APIRegion = "us-east-1"
	}
	if c.Web.Admin.Username == "" {
		c.Web.Admin.Username = "admin"
	}
	if c.Web.Admin.SessionTTLHours <= 0 {
		c.Web.Admin.SessionTTLHours = 12
	}
	if c.Usage.RetentionHours <= 0 {
		c.Usage.RetentionHours = 720
	}
	if c.Usage.DefaultRateLimit.RequestsPerMinute <= 0 {
		c.Usage.DefaultRateLimit.RequestsPerMinute = 60
	}
	if c.Usage.DefaultRateLimit.RequestsPerHour <= 0 {
		c.Usage.DefaultRateLimit.RequestsPerHour = 1000
	}
	if c.Usage.DefaultRateLimit.RequestsPerDay <= 0 {
		c.Usage.DefaultRateLimit.RequestsPerDay = 10000
	}
	if c.Usage.DefaultRateLimit.Burst <= 0 {
		c.Usage.DefaultRateLimit.Burst = 20
	}
	if c.Usage.Exporters.VictoriaMetrics.IntervalSeconds <= 0 {
		c.Usage.Exporters.VictoriaMetrics.IntervalSeconds = 30
	}
	if c.Agent.Provider == "" {
		c.Agent.Provider = "simple"
	}
	if c.Agent.Model == "" {
		c.Agent.Model = "syna-simple-agent"
	}
	if c.Agent.SystemPrompt == "" {
		c.Agent.SystemPrompt = "You are a SynaMCPs assistant. Answer using the provided knowledge context and cite document IDs when relevant."
	}
	if c.Agent.MaxConversationMessages <= 0 {
		c.Agent.MaxConversationMessages = 100
	}
	if c.Agent.MaxContextDocuments <= 0 {
		c.Agent.MaxContextDocuments = 5
	}
	if c.Agent.MaxContextChars <= 0 {
		c.Agent.MaxContextChars = 6000
	}
	if c.Agent.MaxResponseTokens <= 0 {
		c.Agent.MaxResponseTokens = 512
	}
	if c.Agent.ConversationTTLHours <= 0 {
		c.Agent.ConversationTTLHours = 720
	}
	if len(c.Agent.AllowedTools) == 0 {
		c.Agent.AllowedTools = []string{"knowledge_search", "knowledge_get", "knowledge_save"}
	}
	if c.OAuthAS.AuthorizationCodeTTLSeconds <= 0 {
		c.OAuthAS.AuthorizationCodeTTLSeconds = 300
	}
	if c.OAuthAS.AccessTokenTTLHours <= 0 {
		c.OAuthAS.AccessTokenTTLHours = 24
	}
	if c.OAuthAS.RefreshTokenTTLHours <= 0 {
		c.OAuthAS.RefreshTokenTTLHours = 720
	}
	if c.OAuthAS.DefaultTokenMode == "" {
		c.OAuthAS.DefaultTokenMode = "read_write"
	}
	if c.OAuthAS.DefaultTokenMode != "read" && c.OAuthAS.DefaultTokenMode != "read_write" {
		return fmt.Errorf("oauth_as.default_token_mode must be read or read_write")
	}
	if c.OAuthAS.PublicBaseURL == "" {
		c.OAuthAS.PublicBaseURL = c.Server.PublicBaseURL
	}
	if c.OAuthAS.Enabled && c.OAuthAS.PublicBaseURL == "" {
		return errors.New("oauth_as.enabled requires oauth_as.public_base_url or server.public_base_url")
	}
	if len(c.OAuthAS.AllowedRedirectURIPatterns) == 0 {
		c.OAuthAS.AllowedRedirectURIPatterns = []string{
			"http://localhost*",
			"http://127.0.0.1*",
			"https://*",
		}
	}
	if c.Metadata.DSN == "" {
		return errors.New("metadata_catalog.dsn is required")
	}
	if c.Metadata.PoolMaxConns <= 0 {
		c.Metadata.PoolMaxConns = 20
	}
	if c.Metadata.PoolMinConns <= 0 {
		c.Metadata.PoolMinConns = 2
	}
	if len(c.API.AllowedOrigins) == 0 {
		return errors.New("api.allowed_origins must not be empty")
	}
	for _, p := range c.OAuth.Providers {
		if p.Issuer == "" || p.Audience == "" {
			return fmt.Errorf("oauth provider %q missing issuer/audience", p.Name)
		}
		if p.JWKSURL == "insecure" {
			if !c.Server.DevMode {
				return fmt.Errorf("oauth provider %q uses jwks_url=insecure but server.dev_mode is false", p.Name)
			}
			if !isLoopbackListenAddr(c.Server.ListenAddr) {
				return fmt.Errorf("oauth provider %q uses jwks_url=insecure but listen_addr %q is not loopback-only", p.Name, c.Server.ListenAddr)
			}
		}
	}
	return nil
}

func isLoopbackListenAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = strings.TrimPrefix(addr, ":")
	}
	if host == "" || host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func resolveSecret(value string) string {
	if strings.HasPrefix(value, "env:") {
		return os.Getenv(strings.TrimPrefix(value, "env:"))
	}
	if strings.HasPrefix(value, "$") {
		return os.Getenv(strings.TrimPrefix(value, "$"))
	}
	if strings.HasPrefix(value, "literal:") {
		return strings.TrimPrefix(value, "literal:")
	}
	return value
}

func loadDotEnvCandidates(configPath string) {
	candidates := []string{".env"}
	if configPath != "" {
		configDir := filepath.Dir(configPath)
		candidates = append(candidates,
			filepath.Join(configDir, ".env"),
			filepath.Join(configDir, "..", ".env"),
		)
	}
	for _, candidate := range candidates {
		loadDotEnv(candidate)
	}
}

func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		value = strings.Trim(value, `"'`)
		if key == "" || os.Getenv(key) != "" {
			continue
		}
		_ = os.Setenv(key, value)
	}
}
