package apisrv

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Frozen upstream defaults kept for drop-in compatibility.
const (
	defaultAuthorizeURL   = "https://openapi.alipan.com/oauth/authorize"
	defaultTokenURL       = "https://openapi.alipan.com/oauth/access_token"
	defaultScope          = "user:base,file:all:read,file:all:write"
	defaultQRAuthorizeURL = "https://openapi.alipan.com/oauth/authorize/qrcode"
	defaultQRStatusURL    = "https://openapi.alipan.com/oauth/qrcode/{sid}/status"

	defaultPort            = 8030
	defaultSessionTTL      = 300 * time.Second
	defaultSessionsPerIP   = 10
	minSessionTTL          = 60 * time.Second
	maxSessionTTL          = 1800 * time.Second
	minSigningSecretLength = 32
)

// Config is the complete service configuration, read from the existing --config file.
type Config struct {
	Server ServerConfig
	Trust  TrustConfig
	Aliyun AliyunConfig
	// TrustDatabase and StatsDatabase live next to the config file, exactly like the
	// frozen Python service (data/trust.db and data/sync-stats.db).
	TrustDatabase string
	StatsDatabase string
}

// ServerConfig is the server section.
type ServerConfig struct {
	Host              string
	Port              int
	PublicBaseURL     string
	SigningSecret     string
	SessionTTL        time.Duration
	MaxSessionsPerIP  int
	TrustProxyHeaders bool
	// PauseNewSessions is the cut-over switch. While it is on, POST /v1/aliyun/sessions
	// is refused with 503 so no new authorization starts on this instance, while the
	// callback, status and claim endpoints keep draining the sessions already issued.
	// Clients that still need a token re-authorize against the replacing service.
	PauseNewSessions bool
}

// TrustConfig is the trust section: the shared secret of the release publisher.
type TrustConfig struct {
	APIKey string
}

// AliyunConfig is the aliyun section plus the derived signing secret.
type AliyunConfig struct {
	ClientID       string
	ClientSecret   string
	AuthorizeURL   string
	TokenURL       string
	QRAuthorizeURL string
	QRStatusURL    string
	CallbackURL    string
	Scope          string
	SigningSecret  string
}

type rawConfig struct {
	Server struct {
		Host              string `yaml:"host"`
		Port              *int   `yaml:"port"`
		PublicBaseURL     string `yaml:"public_base_url"`
		SigningSecret     string `yaml:"signing_secret"`
		SessionTTL        *int   `yaml:"session_ttl"`
		MaxSessionsPerIP  *int   `yaml:"max_sessions_per_ip"`
		TrustProxyHeaders bool   `yaml:"trust_proxy_headers"`
		PauseNewSessions  bool   `yaml:"pause_new_sessions"`
	} `yaml:"server"`
	Trust struct {
		APIKey string `yaml:"api_key"`
	} `yaml:"trust"`
	Aliyun struct {
		ClientID       string `yaml:"client_id"`
		ClientSecret   string `yaml:"client_secret"`
		CallbackURL    string `yaml:"callback_url"`
		AuthorizeURL   string `yaml:"authorize_url"`
		TokenURL       string `yaml:"token_url"`
		QRAuthorizeURL string `yaml:"qr_authorize_url"`
		QRStatusURL    string `yaml:"qr_status_url"`
		Scope          string `yaml:"scope"`
	} `yaml:"aliyun"`
}

// LoadConfig reads and validates the service configuration.
func LoadConfig(path string) (Config, error) {
	resolved, err := filepath.Abs(path)
	if err != nil {
		return Config{}, err
	}
	raw, err := os.ReadFile(resolved)
	if err != nil {
		return Config{}, err
	}
	var document rawConfig
	if err := yaml.Unmarshal(raw, &document); err != nil {
		return Config{}, fmt.Errorf("invalid config: %w", err)
	}
	pushKey := document.Trust.APIKey
	if pushKey != "" && !validPushKey(pushKey) {
		return Config{}, fmt.Errorf("trust.api_key must be 32 to 256 printable ASCII characters without spaces")
	}
	publicBaseURL, err := validatedURL("server.public_base_url", document.Server.PublicBaseURL, true)
	if err != nil {
		return Config{}, err
	}
	clientID := strings.TrimSpace(document.Aliyun.ClientID)
	clientSecret := strings.TrimSpace(document.Aliyun.ClientSecret)
	signingSecret := strings.TrimSpace(document.Server.SigningSecret)
	if clientID == "" || clientSecret == "" {
		return Config{}, fmt.Errorf("aliyun.client_id and aliyun.client_secret are required")
	}
	if len(signingSecret) < minSigningSecretLength {
		return Config{}, fmt.Errorf("server.signing_secret must contain at least 32 characters")
	}
	callbackURL := strings.TrimSpace(document.Aliyun.CallbackURL)
	if callbackURL == "" {
		callbackURL = publicBaseURL + "/v1/aliyun/callback"
	}
	callbackURL, err = validatedURL("aliyun.callback_url", callbackURL, true)
	if err != nil {
		return Config{}, err
	}
	authorizeURL, err := validatedURL("aliyun.authorize_url", firstNonEmpty(document.Aliyun.AuthorizeURL, defaultAuthorizeURL), false)
	if err != nil {
		return Config{}, err
	}
	tokenURL, err := validatedURL("aliyun.token_url", firstNonEmpty(document.Aliyun.TokenURL, defaultTokenURL), false)
	if err != nil {
		return Config{}, err
	}
	qrAuthorizeURL, err := validatedURL("aliyun.qr_authorize_url", firstNonEmpty(document.Aliyun.QRAuthorizeURL, defaultQRAuthorizeURL), false)
	if err != nil {
		return Config{}, err
	}
	qrStatusURL, err := validatedURL("aliyun.qr_status_url", firstNonEmpty(document.Aliyun.QRStatusURL, defaultQRStatusURL), false)
	if err != nil {
		return Config{}, err
	}
	port := defaultPort
	if document.Server.Port != nil && *document.Server.Port != 0 {
		port = *document.Server.Port
	}
	ttl := defaultSessionTTL
	if document.Server.SessionTTL != nil && *document.Server.SessionTTL != 0 {
		ttl = time.Duration(*document.Server.SessionTTL) * time.Second
	}
	ttl = max(minSessionTTL, min(ttl, maxSessionTTL))
	maxPerIP := defaultSessionsPerIP
	if document.Server.MaxSessionsPerIP != nil && *document.Server.MaxSessionsPerIP != 0 {
		maxPerIP = *document.Server.MaxSessionsPerIP
	}
	maxPerIP = max(1, maxPerIP)
	host := document.Server.Host
	if host == "" {
		host = "0.0.0.0"
	}
	directory := filepath.Dir(resolved)
	return Config{
		Server: ServerConfig{
			Host:              host,
			Port:              port,
			PublicBaseURL:     publicBaseURL,
			SigningSecret:     signingSecret,
			SessionTTL:        ttl,
			MaxSessionsPerIP:  maxPerIP,
			TrustProxyHeaders: document.Server.TrustProxyHeaders,
			PauseNewSessions:  document.Server.PauseNewSessions,
		},
		Trust:         TrustConfig{APIKey: pushKey},
		TrustDatabase: filepath.Join(directory, "trust.db"),
		StatsDatabase: filepath.Join(directory, "sync-stats.db"),
		Aliyun: AliyunConfig{
			ClientID:       clientID,
			ClientSecret:   clientSecret,
			AuthorizeURL:   authorizeURL,
			TokenURL:       tokenURL,
			QRAuthorizeURL: qrAuthorizeURL,
			QRStatusURL:    qrStatusURL,
			CallbackURL:    callbackURL,
			Scope:          firstNonEmpty(strings.TrimSpace(document.Aliyun.Scope), defaultScope),
			SigningSecret:  signingSecret,
		},
	}, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func validPushKey(key string) bool {
	if len(key) < 32 || len(key) > 256 {
		return false
	}
	for _, char := range key {
		if char < 33 || char > 126 {
			return false
		}
	}
	return true
}

func validatedURL(name, value string, allowLoopbackHTTP bool) (string, error) {
	normalized := strings.TrimRight(strings.TrimSpace(value), "/")
	parsed, err := url.Parse(normalized)
	if err != nil {
		return "", fmt.Errorf("invalid %s", name)
	}
	loopbackHTTP := allowLoopbackHTTP && parsed.Scheme == "http" &&
		(parsed.Hostname() == "127.0.0.1" || parsed.Hostname() == "localhost" || parsed.Hostname() == "::1")
	if parsed.Scheme != "https" && !loopbackHTTP {
		return "", fmt.Errorf("%s must use HTTPS", name)
	}
	if parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("invalid %s", name)
	}
	return normalized, nil
}
