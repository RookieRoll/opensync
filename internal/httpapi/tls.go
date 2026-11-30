package httpapi

import (
	"crypto/tls"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// HTTPSController is the TLS listener state machine behind /svr/settings/https.
// It reproduces service/system/httpsListener.py, including the file format:
// data/https.pem holds an optional "# TaoSync: HTTPS port <n>" header line, an
// optional "# TaoSync: HTTPS disabled" header line, then the PEM key pair.
type HTTPSController interface {
	Status() (map[string]any, error)
	Apply(enabled bool, certificate, privateKey *string, port *int) (map[string]any, error)
	Clear() (map[string]any, error)
}

// TLS errors carry locale keys, never uploaded key material.
var (
	ErrHTTPSInvalidPair   = errors.New("https_invalid_pair")
	ErrHTTPSInvalidPort   = errors.New("https_invalid_port")
	ErrHTTPSPortBusy      = errors.New("https_port_unavailable")
	ErrHTTPSStorage       = errors.New("https_storage_error")
)

const (
	httpsDisabledHeader = "# TaoSync: HTTPS disabled"
	httpsPortPrefix     = "# TaoSync: HTTPS port "
	httpDebugPort       = 8024
)

// HTTPSListener is the concrete controller.
type HTTPSListener struct {
	mu        sync.Mutex
	Path      string
	HTTPPort  int
	DefaultPort int
	// Listen starts a TLS server on port; supplied by the assembler so tests can
	// substitute a fake.
	Listen     func(cert tls.Certificate, port int) (Closer, error)
	server     Closer
	activePort int
}

// NewHTTPSListener returns a controller bound to data/https.pem.
func NewHTTPSListener(path string, httpPort, defaultPort int, listen func(tls.Certificate, int) (Closer, error)) *HTTPSListener {
	return &HTTPSListener{Path: path, HTTPPort: httpPort, DefaultPort: defaultPort, Listen: listen}
}

type httpsState struct {
	port    int
	enabled bool
	pem     []byte
}

// restore reads the state file exactly like HttpsListener.read_config.
func (l *HTTPSListener) readConfig() (httpsState, error) {
	state := httpsState{port: l.DefaultPort}
	pem, err := os.ReadFile(l.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return state, nil
		}
		return state, ErrHTTPSStorage
	}
	if strings.HasPrefix(string(pem), httpsPortPrefix) {
		line, rest, found := strings.Cut(string(pem), "\n")
		if !found {
			rest = ""
		}
		portText := strings.TrimPrefix(line, httpsPortPrefix)
		port, convErr := strconv.Atoi(portText)
		if convErr != nil {
			return state, ErrHTTPSInvalidPort
		}
		state.port = port
		pem = []byte(rest)
	}
	state.enabled = len(pem) > 0 && !strings.HasPrefix(string(pem), httpsDisabledHeader)
	state.pem = []byte(strings.TrimPrefix(string(pem), httpsDisabledHeader))
	return state, nil
}

// Status is HttpsListener.status.
func (l *HTTPSListener) Status() (map[string]any, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	state, err := l.readConfig()
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"enabled":    l.server != nil,
		"configured": len(state.pem) > 0,
		"autoStart":  state.enabled,
		"port":       state.port,
		"httpPort":   l.HTTPPort,
	}, nil
}

// validatePort is HttpsListener.validate_port.
func (l *HTTPSListener) validatePort(port int) error {
	if port < 1 || port > 65535 || port == httpDebugPort || port == l.HTTPPort {
		return ErrHTTPSInvalidPort
	}
	return nil
}

const maxKeyBytes = 256 * 1024

// Apply is HttpsListener.apply.
func (l *HTTPSListener) Apply(enabled bool, certificate, privateKey *string, port *int) (map[string]any, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	saved, err := l.readConfig()
	if err != nil {
		return nil, err
	}
	effectivePort := saved.port
	if port != nil {
		effectivePort = *port
	}
	if effectivePort != 0 || l.DefaultPort != 0 {
		if err := l.validatePort(effectivePort); err != nil {
			return nil, err
		}
	}
	pem := saved.pem
	switch {
	case enabled && (certificate != nil || privateKey != nil):
		certText, keyText := "", ""
		if certificate != nil {
			certText = *certificate
		}
		if privateKey != nil {
			keyText = *privateKey
		}
		if !isASCII(certText) || !isASCII(keyText) || len(certText) > maxKeyBytes || len(keyText) > maxKeyBytes {
			return nil, ErrHTTPSInvalidPair
		}
		if !strings.HasPrefix(strings.TrimSpace(certText), "-----BEGIN CERTIFICATE-----") ||
			strings.Contains(certText, "PRIVATE KEY") || strings.Contains(keyText, "CERTIFICATE") {
			return nil, ErrHTTPSInvalidPair
		}
		pem = []byte(strings.TrimSpace(certText) + "\n" + strings.TrimSpace(keyText) + "\n")
	case enabled && len(pem) == 0:
		return nil, ErrHTTPSInvalidPair
	case enabled == saved.enabled && (l.server != nil) == enabled && effectivePort == saved.port:
		return l.statusLocked(), nil
	}
	if err := l.commit(pem, enabled, effectivePort); err != nil {
		if errors.Is(err, ErrHTTPSInvalidPair) || errors.Is(err, ErrHTTPSInvalidPort) ||
			errors.Is(err, ErrHTTPSPortBusy) || errors.Is(err, ErrHTTPSStorage) {
			return nil, err
		}
		return nil, ErrHTTPSStorage
	}
	return l.statusLocked(), nil
}

// commit writes the state file atomically and swaps the listener.
func (l *HTTPSListener) commit(pem []byte, enable bool, port int) error {
	content := pem
	if !enable && len(content) > 0 {
		content = append([]byte(httpsDisabledHeader+"\n"), content...)
	}
	if port != l.DefaultPort {
		content = append([]byte(httpsPortPrefix+strconv.Itoa(port)+"\n"), content...)
	}
	dir := filepath.Dir(l.Path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ErrHTTPSStorage
	}
	tmp, err := os.CreateTemp(dir, "https-*.pem")
	if err != nil {
		return ErrHTTPSStorage
	}
	staged := tmp.Name()
	defer os.Remove(staged)
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return ErrHTTPSStorage
	}
	if err := tmp.Close(); err != nil {
		return ErrHTTPSStorage
	}
	if !enable {
		if err := os.Rename(staged, l.Path); err != nil {
			return ErrHTTPSStorage
		}
		l.stopLocked()
		return nil
	}
	pair, err := tls.X509KeyPair(content, content)
	if err != nil {
		// The frozen version validates the pair by loading it from disk; do the same
		// on the staged file so a partial write can never become active.
		loaded, loadErr := tls.LoadX509KeyPair(staged, staged)
		if loadErr != nil {
			return ErrHTTPSInvalidPair
		}
		pair = loaded
	}
	if l.Listen == nil {
		return ErrHTTPSPortBusy
	}
	restart := l.server == nil || port != l.activePort
	var next Closer
	if restart {
		next, err = l.Listen(pair, port)
		if err != nil {
			return ErrHTTPSPortBusy
		}
	}
	if err := os.Rename(staged, l.Path); err != nil {
		if next != nil {
			_ = next.Close()
		}
		return ErrHTTPSStorage
	}
	if next != nil {
		l.stopLocked()
		l.server = next
		l.activePort = port
	}
	return nil
}

// Clear is HttpsListener.clear.
func (l *HTTPSListener) Clear() (map[string]any, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	state, err := l.readConfig()
	if err != nil {
		return nil, err
	}
	if state.port == l.DefaultPort {
		if removeErr := os.Remove(l.Path); removeErr != nil && !os.IsNotExist(removeErr) {
			return nil, ErrHTTPSStorage
		}
	} else if commitErr := l.commit(nil, false, state.port); commitErr != nil {
		return nil, ErrHTTPSStorage
	}
	l.stopLocked()
	return l.statusLocked(), nil
}

func (l *HTTPSListener) statusLocked() map[string]any {
	state, err := l.readConfig()
	if err != nil {
		return map[string]any{"enabled": l.server != nil, "configured": false, "autoStart": false,
			"port": l.DefaultPort, "httpPort": l.HTTPPort}
	}
	return map[string]any{
		"enabled":    l.server != nil,
		"configured": len(state.pem) > 0,
		"autoStart":  state.enabled,
		"port":       state.port,
		"httpPort":   l.HTTPPort,
	}
}

func (l *HTTPSListener) stopLocked() {
	if l.server != nil {
		_ = l.server.Close()
		l.server = nil
		l.activePort = 0
	}
}

// Restore starts the listener when data/https.pem enables it (HttpsListener.restore).
func (l *HTTPSListener) Restore() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	state, err := l.readConfig()
	if err != nil {
		return err
	}
	if !state.enabled {
		return nil
	}
	if state.port != 0 || l.DefaultPort != 0 {
		if err := l.validatePort(state.port); err != nil {
			return err
		}
	}
	if l.Listen == nil {
		return nil
	}
	pair, err := tls.LoadX509KeyPair(l.Path, l.Path)
	if err != nil {
		return ErrHTTPSInvalidPair
	}
	server, err := l.Listen(pair, state.port)
	if err != nil {
		return ErrHTTPSPortBusy
	}
	l.server = server
	l.activePort = state.port
	return nil
}

// ActivePort reports the port currently serving TLS, 0 when disabled.
func (l *HTTPSListener) ActivePort() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.activePort
}

// isASCII reports whether every byte is 7-bit, matching str.isascii().
func isASCII(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] > 0x7f {
			return false
		}
	}
	return true
}
