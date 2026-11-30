package apisrv

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ErrInvalidRefreshProof is returned when the client cannot prove it owns the refresh token.
var ErrInvalidRefreshProof = errors.New("invalid refresh proof")

// Tokens is the Aliyun OAuth token bundle handed to clients.
type Tokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	TokenType    string `json:"token_type"`
	RefreshProof string `json:"refresh_proof"`
}

// QRSession is one upstream QR authorization session.
type QRSession struct {
	SID              string
	AuthorizationURL string
}

// QRStatus is the upstream QR scan state.
type QRStatus struct {
	Status   string
	AuthCode string
}

// OAuthClient talks to the Aliyun OAuth endpoints. The client secret never leaves the server.
type OAuthClient struct {
	config AliyunConfig
	http   *http.Client
}

// NewOAuthClient builds the client with the frozen 45 second upstream timeouts.
func NewOAuthClient(config AliyunConfig) *OAuthClient {
	return &OAuthClient{config: config, http: &http.Client{Timeout: 60 * time.Second}}
}

// AuthorizationURL builds the callback-flow authorization URL for one state value.
func (c *OAuthClient) AuthorizationURL(state string) string {
	pairs := [][2]string{
		{"client_id", c.config.ClientID},
		{"redirect_uri", c.config.CallbackURL},
		{"scope", c.config.Scope},
		{"response_type", "code"},
		{"state", state},
	}
	return c.config.AuthorizeURL + "?" + encodePairs(pairs)
}

// ExchangeCode trades a callback code for tokens.
func (c *OAuthClient) ExchangeCode(code string) (*Tokens, error) {
	return c.token(map[string]any{
		"client_id":     c.config.ClientID,
		"client_secret": c.config.ClientSecret,
		"grant_type":    "authorization_code",
		"code":          code,
		"redirect_uri":  c.config.CallbackURL,
	})
}

// CreateQRSession starts an upstream QR authorization.
func (c *OAuthClient) CreateQRSession() (QRSession, error) {
	scopes := []string{}
	for _, item := range strings.Split(c.config.Scope, ",") {
		if item != "" {
			scopes = append(scopes, item)
		}
	}
	status, data, err := c.postJSON(c.config.QRAuthorizeURL, map[string]any{
		"client_id":     c.config.ClientID,
		"client_secret": c.config.ClientSecret,
		"scopes":        scopes,
		"width":         480,
		"height":        480,
	})
	if err != nil {
		return QRSession{}, err
	}
	payload := data
	if nested, ok := data["data"].(map[string]any); ok {
		payload = nested
	}
	sid := strings.TrimSpace(asString(payload["sid"]))
	if status >= 400 || sid == "" {
		return QRSession{}, oauthError("Aliyun QR authorization failed", status, payload)
	}
	return QRSession{
		SID:              sid,
		AuthorizationURL: "https://www.aliyundrive.com/o/oauth/authorize?" + encodePairs([][2]string{{"sid", sid}}),
	}, nil
}

// QRStatus polls the upstream QR session state.
func (c *OAuthClient) QRStatus(sid string) (QRStatus, error) {
	target := strings.ReplaceAll(c.config.QRStatusURL, "{sid}", escapeComponent(sid))
	response, err := c.http.Get(target)
	if err != nil {
		return QRStatus{}, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return QRStatus{}, err
	}
	data := decodeObject(body)
	payload := data
	if nested, ok := data["data"].(map[string]any); ok {
		payload = nested
	}
	if response.StatusCode >= 400 {
		return QRStatus{}, oauthError("Aliyun QR status failed", response.StatusCode, payload)
	}
	authCode := asString(payload["authCode"])
	if authCode == "" {
		authCode = asString(payload["auth_code"])
	}
	return QRStatus{Status: asString(payload["status"]), AuthCode: authCode}, nil
}

// ExchangeQRCode trades a QR authorization code for tokens.
func (c *OAuthClient) ExchangeQRCode(code string) (*Tokens, error) {
	return c.token(map[string]any{
		"client_id":     c.config.ClientID,
		"client_secret": c.config.ClientSecret,
		"grant_type":    "authorization_code",
		"code":          code,
	})
}

// Refresh exchanges a refresh token, but only for a client that proves it holds it.
func (c *OAuthClient) Refresh(refreshToken, refreshProof string) (*Tokens, error) {
	if subtle.ConstantTimeCompare([]byte(c.Proof(refreshToken)), []byte(refreshProof)) != 1 {
		return nil, ErrInvalidRefreshProof
	}
	return c.token(map[string]any{
		"client_id":     c.config.ClientID,
		"client_secret": c.config.ClientSecret,
		"grant_type":    "refresh_token",
		"refresh_token": refreshToken,
	})
}

// Proof is the HMAC-SHA256 of a refresh token under the server signing secret.
func (c *OAuthClient) Proof(refreshToken string) string {
	mac := hmac.New(sha256.New, []byte(c.config.SigningSecret))
	mac.Write([]byte(refreshToken))
	return hex.EncodeToString(mac.Sum(nil))
}

func (c *OAuthClient) token(payload map[string]any) (*Tokens, error) {
	status, data, err := c.postJSON(c.config.TokenURL, payload)
	if err != nil {
		return nil, err
	}
	accessToken := asString(data["access_token"])
	if status >= 400 || accessToken == "" {
		return nil, oauthError("Aliyun OAuth failed", status, data)
	}
	refreshToken := asString(data["refresh_token"])
	if refreshToken == "" {
		refreshToken = asString(payload["refresh_token"])
	}
	expiresIn := 7200
	if value, ok := asInt(data["expires_in"]); ok {
		expiresIn = value
	} else if value, ok := asInt(data["expire_in"]); ok {
		expiresIn = value
	}
	tokenType := asString(data["token_type"])
	if tokenType == "" {
		tokenType = "Bearer"
	}
	if refreshToken == "" {
		return nil, errors.New("Aliyun OAuth failed: refresh_token is missing")
	}
	return &Tokens{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		ExpiresIn:    expiresIn,
		TokenType:    tokenType,
		RefreshProof: c.Proof(refreshToken),
	}, nil
}

func (c *OAuthClient) postJSON(target string, payload map[string]any) (int, map[string]any, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	request, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := c.http.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return 0, nil, err
	}
	return response.StatusCode, decodeObject(raw), nil
}

func oauthError(prefix string, status int, data map[string]any) error {
	message := firstNonEmpty(
		asString(data["message"]),
		asString(data["error_description"]),
		asString(data["error"]),
	)
	if message == "" {
		message = fmt.Sprintf("HTTP %d", status)
	}
	return fmt.Errorf("%s: %s", prefix, message)
}

func decodeObject(raw []byte) map[string]any {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return map[string]any{}
	}
	if object, ok := value.(map[string]any); ok {
		return object
	}
	return map[string]any{}
}

func asString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case nil:
		return ""
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case json.Number:
		return typed.String()
	default:
		return fmt.Sprint(typed)
	}
}

func asInt(value any) (int, bool) {
	switch typed := value.(type) {
	case float64:
		return int(typed), true
	case json.Number:
		parsed, err := strconv.Atoi(typed.String())
		if err != nil {
			return 0, false
		}
		return parsed, true
	case string:
		parsed, err := strconv.Atoi(typed)
		if err != nil {
			return 0, false
		}
		return parsed, true
	}
	return 0, false
}

func encodePairs(pairs [][2]string) string {
	var builder strings.Builder
	for index, pair := range pairs {
		if index > 0 {
			builder.WriteByte('&')
		}
		builder.WriteString(url.QueryEscape(pair[0]))
		builder.WriteByte('=')
		builder.WriteString(url.QueryEscape(pair[1]))
	}
	return builder.String()
}

func escapeComponent(value string) string {
	var builder strings.Builder
	for _, char := range []byte(value) {
		switch {
		case char >= 'A' && char <= 'Z', char >= 'a' && char <= 'z', char >= '0' && char <= '9',
			char == '_', char == '.', char == '-', char == '~':
			builder.WriteByte(char)
		default:
			fmt.Fprintf(&builder, "%%%02X", char)
		}
	}
	return builder.String()
}
