package httpapi

import (
	"errors"
	"net/http"
	"strings"
)

// httpsSettings is controller/systemController.Https.
//
//	GET    /svr/settings/https -> listener status
//	PUT    /svr/settings/https -> apply {enabled, certificate?, privateKey?, port?}
//	DELETE /svr/settings/https -> clear the stored pair
//
// Cache-Control is no-store on every response, as in the frozen handler.
func (s *Server) httpsSettings(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	w.Header().Set("Cache-Control", "no-store")
	if s.https == nil {
		return nil, NotImplemented(ctx, "https "+r.Method+" /svr/settings/https")
	}
	switch r.Method {
	case http.MethodGet:
		status, err := s.https.Status()
		return status, translateHTTPSError(ctx, err)
	case http.MethodPut:
		// The frozen handler rejects a query string or a non-JSON content type
		// before touching the payload.
		if ctx.Request.HasQuery() ||
			!strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			return nil, KeyError("https_invalid_pair")
		}
		enabledValue, hasEnabled := ctx.Request.Raw("enabled")
		enabledBool, isBool := enabledValue.(bool)
		if !hasEnabled || !isBool {
			return nil, KeyError("https_invalid_pair")
		}
		certificate, privateKey, err := optionalText(ctx.Request, "certificate", "privateKey")
		if err != nil {
			return nil, err
		}
		port, err := optionalPort(ctx.Request, "port")
		if err != nil {
			return nil, err
		}
		status, applyErr := s.https.Apply(enabledBool, certificate, privateKey, port)
		return status, translateHTTPSError(ctx, applyErr)
	case http.MethodDelete:
		status, err := s.https.Clear()
		return status, translateHTTPSError(ctx, err)
	}
	return nil, NotImplemented(ctx, "https "+r.Method+" /svr/settings/https")
}

// optionalText reads optional string fields; a null value counts as absent.
func optionalText(req *Request, names ...string) (*string, *string, error) {
	out := make([]*string, len(names))
	for i, name := range names {
		argument := req.Get(name)
		if !argument.Present() {
			continue
		}
		text, ok := argument.Str()
		if !ok {
			return nil, nil, KeyError("https_invalid_pair")
		}
		value := text
		out[i] = &value
	}
	return out[0], out[1], nil
}

// optionalPort reads the optional port field, rejecting a non-integer value.
func optionalPort(req *Request, name string) (*int, error) {
	argument := req.Get(name)
	if !argument.Present() {
		return nil, nil
	}
	value, err := argument.Int()
	if err != nil {
		return nil, KeyError("https_invalid_port")
	}
	port := int(value)
	return &port, nil
}

// translateHTTPSError maps the controller's locale-keyed errors to business errors.
func translateHTTPSError(ctx *Context, err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, ErrHTTPSInvalidPair):
		return KeyError("https_invalid_pair")
	case errors.Is(err, ErrHTTPSInvalidPort):
		return KeyError("https_invalid_port")
	case errors.Is(err, ErrHTTPSPortBusy):
		return KeyError("https_port_unavailable")
	case errors.Is(err, ErrHTTPSStorage):
		return KeyError("https_storage_error")
	}
	return err
}
