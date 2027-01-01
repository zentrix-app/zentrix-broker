package config

import (
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
)

// Config holds all broker-svc configuration.
type Config struct {
	Environment string         `yaml:"environment"`
	Server      ServerConfig   `yaml:"server"`
	Logger      LoggerConfig   `yaml:"logger"`
	Database    DatabaseConfig `yaml:"database"`
	// Webhooks maps a broker code (the :broker path segment) to its tenant and
	// HMAC secret. Loaded only from env BROKER_WEBHOOK_SECRETS, never from YAML.
	Webhooks map[string]WebhookSource `yaml:"-"`
	// Statements maps a broker code to the endpoint its daily statement is pulled
	// from. Loaded only from env BROKER_STATEMENT_SOURCES.
	Statements map[string]StatementSourceConfig `yaml:"-"`
	// StatementPullHourUTC is the hour (0-23) after which yesterday's statement is pulled.
	StatementPullHourUTC int `yaml:"statementPullHourUTC"`
	// Tenants maps every configured broker code to its tenant.
	Tenants map[string]uuid.UUID `yaml:"-"`
	// DataEncryptionKey opens the secrets in broker_connections. Only from env DATA_ENCRYPTION_KEY.
	DataEncryptionKey string `yaml:"-"`
	// TestCodes are the brokers that may delete their clients and trades from Zentrix. Only from env BROKER_TEST_CODES.
	TestCodes []string `yaml:"-"`
	// ConnectionRefresh is how often broker_connections is re-read.
	ConnectionRefresh time.Duration `yaml:"-"`
	// Local relaxes the statement URL rules; it needs an explicit APP_ENV because the shipped YAML says development.
	Local bool `yaml:"-"`
}

type ServerConfig struct {
	Port           string `yaml:"port"`
	ReadBufferSize int    `yaml:"readBufferSize"`
	BodyLimit      int    `yaml:"bodyLimit"`
}

type LoggerConfig struct {
	Level  string `yaml:"level"`
	Stdout bool   `yaml:"stdout"`
}

type DatabaseConfig struct {
	Host                   string `yaml:"host"`
	Port                   string `yaml:"port"`
	User                   string `yaml:"user"`
	Password               string `yaml:"password"`
	DBName                 string `yaml:"dbname"`
	SSLMode                string `yaml:"sslmode"`
	MaxOpenConns           int    `yaml:"max_open_conns"`
	MaxIdleConns           int    `yaml:"max_idle_conns"`
	ConnMaxLifetimeMinutes int    `yaml:"conn_max_lifetime_minute"`
}

// LoadConfig loads configuration from YAML file with fallback to environment variables.
func LoadConfig() *Config {
	var config Config
	configPath := getEnv("CONFIG_PATH", "configs/config.yaml")

	data, err := tryReadFile(configPath, "backend/"+configPath, "../"+configPath, "../../"+configPath, "services/broker-svc/"+configPath)
	if err != nil {
		log.Printf("Notice: broker-svc config file not loaded: %v, falling back to environment variables", err)
	} else if len(data) > 0 {
		if err := yaml.Unmarshal(data, &config); err != nil {
			log.Fatalf("Failed to parse broker-svc config file: %v", err)
		}
	}

	// Environment variable overrides (12-Factor App)
	config.Environment = getEnv("APP_ENV", defaultString(config.Environment, "development"))
	config.Server.Port = getEnv("PORT", defaultString(config.Server.Port, "8082"))
	if rbs := os.Getenv("READ_BUFFER_SIZE"); rbs != "" {
		if val, err := strconv.Atoi(rbs); err == nil && val > 0 {
			config.Server.ReadBufferSize = val
		}
	}
	if config.Server.ReadBufferSize <= 0 {
		config.Server.ReadBufferSize = 16384
	}

	if bl := os.Getenv("BODY_LIMIT"); bl != "" {
		if val, err := strconv.Atoi(bl); err == nil && val > 0 {
			config.Server.BodyLimit = val
		}
	}
	if config.Server.BodyLimit <= 0 {
		config.Server.BodyLimit = 10 * 1024 * 1024 // 10MB
	}

	config.Logger.Level = getEnv("LOG_LEVEL", defaultString(config.Logger.Level, "info"))

	config.Database.Host = getEnv("DB_HOST", defaultString(config.Database.Host, "127.0.0.1"))
	config.Database.Port = getEnv("DB_PORT", defaultString(config.Database.Port, "5433"))
	config.Database.User = getEnv("DB_USER", defaultString(config.Database.User, "admin"))
	config.Database.Password = getEnv("DB_PASSWORD", defaultString(config.Database.Password, "admin123"))
	config.Database.DBName = getEnv("DB_NAME", defaultString(config.Database.DBName, "zentrix"))
	config.Database.SSLMode = getEnv("DB_SSLMODE", defaultString(config.Database.SSLMode, "disable"))

	if moc := os.Getenv("DB_MAX_OPEN_CONNS"); moc != "" {
		if val, err := strconv.Atoi(moc); err == nil && val > 0 {
			config.Database.MaxOpenConns = val
		}
	}
	if config.Database.MaxOpenConns <= 0 {
		config.Database.MaxOpenConns = 20
	}

	if mic := os.Getenv("DB_MAX_IDLE_CONNS"); mic != "" {
		if val, err := strconv.Atoi(mic); err == nil && val > 0 {
			config.Database.MaxIdleConns = val
		}
	}
	if config.Database.MaxIdleConns <= 0 {
		config.Database.MaxIdleConns = 5
	}

	if ltm := os.Getenv("DB_CONN_MAX_LIFETIME"); ltm != "" {
		if val, err := strconv.Atoi(ltm); err == nil && val > 0 {
			config.Database.ConnMaxLifetimeMinutes = val
		}
	}
	if config.Database.ConnMaxLifetimeMinutes <= 0 {
		config.Database.ConnMaxLifetimeMinutes = 60
	}

	config.TestCodes = splitNonEmpty(strings.ToLower(os.Getenv("BROKER_TEST_CODES")))

	webhookEnv := os.Getenv("BROKER_WEBHOOK_SECRETS")
	if webhookEnv == "" {
		singleSecret := os.Getenv("BROKER_WEBHOOK_SECRET")
		if singleSecret != "" {
			brokerCode, tenantID := singleBroker("BROKER_WEBHOOK_SECRET")
			webhookEnv = fmt.Sprintf("%s:%s:%s", brokerCode, tenantID, singleSecret)
		}
	}
	webhooks, err := ParseWebhookSources(webhookEnv)
	if err != nil {
		log.Fatalf("BROKER_WEBHOOK_SECRETS: %v", err)
	}
	config.Webhooks = webhooks

	statementEnv := os.Getenv("BROKER_STATEMENT_SOURCES")
	if statementEnv == "" {
		singleURL := os.Getenv("BROKER_STATEMENT_URL")
		singleToken := os.Getenv("BROKER_STATEMENT_TOKEN")
		if singleURL != "" && singleToken != "" {
			brokerCode, tenantID := singleBroker("BROKER_STATEMENT_URL")
			statementEnv = fmt.Sprintf("%s|%s|%s|%s", brokerCode, tenantID, singleURL, singleToken)
		}
	}
	statements, err := ParseStatementSources(statementEnv)
	if err != nil {
		log.Fatalf("BROKER_STATEMENT_SOURCES: %v", err)
	}
	config.Statements = statements

	if h := os.Getenv("BROKER_STATEMENT_PULL_HOUR_UTC"); h != "" {
		val, err := strconv.Atoi(h)
		if err != nil || val < 0 || val > 23 {
			log.Fatal("BROKER_STATEMENT_PULL_HOUR_UTC must be 0..23")
		}
		config.StatementPullHourUTC = val
	} else if config.StatementPullHourUTC == 0 {
		config.StatementPullHourUTC = 2
	}

	tenants, err := BrokerTenants(webhooks, statements)
	if err != nil {
		log.Fatalf("broker config: %v", err)
	}
	config.Tenants = tenants

	config.DataEncryptionKey = strings.TrimSpace(os.Getenv("DATA_ENCRYPTION_KEY"))
	config.ConnectionRefresh, err = ParseRefreshInterval(os.Getenv("BROKER_CONNECTIONS_REFRESH"))
	if err != nil {
		log.Fatalf("BROKER_CONNECTIONS_REFRESH: %v", err)
	}
	config.Local = IsLocalEnv(os.Getenv("APP_ENV"))

	return &config
}

const (
	defaultConnectionRefresh = 30 * time.Second
	minConnectionRefresh     = time.Second
	maxConnectionRefresh     = 10 * time.Minute
)

// ParseRefreshInterval parses a Go duration; empty means the default.
func ParseRefreshInterval(value string) (time.Duration, error) {
	if value == "" {
		return defaultConnectionRefresh, nil
	}
	d, err := time.ParseDuration(value)
	if err != nil || d < minConnectionRefresh || d > maxConnectionRefresh {
		return 0, fmt.Errorf("must be a duration from %s to %s", minConnectionRefresh, maxConnectionRefresh)
	}
	return d, nil
}

// IsLocalEnv reports whether env names a developer machine; an empty value does not.
func IsLocalEnv(env string) bool {
	return strings.EqualFold(env, "local") || strings.EqualFold(env, "development")
}

// WebhookSource is the tenant a broker's webhook is bound to and the shared
// HMAC secret the broker signs with.
type WebhookSource struct {
	TenantID uuid.UUID
	Secret   []byte
}

// MinWebhookSecretLen keeps secrets out of brute-force range.
const MinWebhookSecretLen = 32

// ParseWebhookSources parses "code:tenant-uuid:secret" entries separated by
// commas, e.g. "exness:9b1d...:<secret>,xm:7c2e...:<secret>". Secrets must not
// contain commas (use hex or base64url).
func ParseWebhookSources(value string) (map[string]WebhookSource, error) {
	sources := map[string]WebhookSource{}
	for _, entry := range splitNonEmpty(value) {
		parts := strings.SplitN(entry, ":", 3)
		if len(parts) != 3 {
			return nil, fmt.Errorf("entry %q must be code:tenant-uuid:secret", strings.SplitN(entry, ":", 2)[0])
		}
		code := strings.ToLower(strings.TrimSpace(parts[0]))
		tenantID, err := uuid.Parse(strings.TrimSpace(parts[1]))
		if err != nil || code == "" {
			return nil, fmt.Errorf("entry for %q has an invalid code or tenant uuid", code)
		}
		secret := strings.TrimSpace(parts[2])
		if len(secret) < MinWebhookSecretLen {
			return nil, fmt.Errorf("secret for %q must be at least %d characters", code, MinWebhookSecretLen)
		}
		if _, dup := sources[code]; dup {
			return nil, fmt.Errorf("duplicate entry for %q", code)
		}
		sources[code] = WebhookSource{TenantID: tenantID, Secret: []byte(secret)}
	}
	return sources, nil
}

// StatementSourceConfig is where a broker's daily statement is pulled from.
type StatementSourceConfig struct {
	TenantID uuid.UUID
	URL      string
	Token    string
}

// ParseStatementSources parses "code|tenant-uuid|https-url|token" entries
// separated by commas ("|" because URLs contain ":").
func ParseStatementSources(value string) (map[string]StatementSourceConfig, error) {
	sources := map[string]StatementSourceConfig{}
	for _, entry := range splitNonEmpty(value) {
		parts := strings.SplitN(entry, "|", 4)
		if len(parts) != 4 {
			return nil, fmt.Errorf("entry %q must be code|tenant-uuid|url|token", strings.SplitN(entry, "|", 2)[0])
		}
		code := strings.ToLower(strings.TrimSpace(parts[0]))
		tenantID, err := uuid.Parse(strings.TrimSpace(parts[1]))
		if err != nil || code == "" {
			return nil, fmt.Errorf("entry for %q has an invalid code or tenant uuid", code)
		}
		u, err := url.Parse(strings.TrimSpace(parts[2]))
		if err != nil || u.Host == "" || !(u.Scheme == "https" || (u.Scheme == "http" && isLoopback(u.Hostname()))) {
			return nil, fmt.Errorf("statement url for %q must be https (http only for localhost, e.g. the broker simulator)", code)
		}
		token := strings.TrimSpace(parts[3])
		if token == "" {
			return nil, fmt.Errorf("token for %q is required", code)
		}
		if _, dup := sources[code]; dup {
			return nil, fmt.Errorf("duplicate entry for %q", code)
		}
		sources[code] = StatementSourceConfig{TenantID: tenantID, URL: u.String(), Token: token}
	}
	return sources, nil
}

func isLoopback(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// BrokerTenants merges the broker -> tenant mapping of both channels and
// refuses a broker mapped to two tenants.
func BrokerTenants(webhooks map[string]WebhookSource, statements map[string]StatementSourceConfig) (map[string]uuid.UUID, error) {
	tenants := map[string]uuid.UUID{}
	for code, w := range webhooks {
		tenants[code] = w.TenantID
	}
	for code, s := range statements {
		if t, ok := tenants[code]; ok && t != s.TenantID {
			return nil, fmt.Errorf("broker %q has different tenants in BROKER_WEBHOOK_SECRETS and BROKER_STATEMENT_SOURCES", code)
		}
		tenants[code] = s.TenantID
	}
	return tenants, nil
}

func tryReadFile(paths ...string) ([]byte, error) {
	var lastErr error
	for _, p := range paths {
		if data, err := os.ReadFile(p); err == nil {
			return data, nil
		} else {
			lastErr = err
		}
	}
	return nil, lastErr
}

func getEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

func defaultString(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

func splitNonEmpty(value string) []string {
	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

// singleBroker returns the broker a single-broker variable belongs to; guessing one could credit the wrong tenant.
func singleBroker(usedBy string) (code, tenantID string) {
	code, tenantID = strings.ToLower(os.Getenv("BROKER_CODE")), os.Getenv("TENANT_ID")
	if code == "" || tenantID == "" {
		log.Fatalf("%s needs BROKER_CODE and TENANT_ID", usedBy)
	}
	return code, tenantID
}
