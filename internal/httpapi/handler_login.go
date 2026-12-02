package httpapi

import (
	"net/http"

	"opensync/internal/auth"
	"opensync/internal/config"
)

// login implements controller/systemController.Login.
//
//	POST   /svr/noAuth/login  {userName, passwd} -> user object, sets the cookie
//	PUT    /svr/noAuth/login  {userName, key, passwd?} -> new password or null
//	DELETE /svr/noAuth/login  -> clears the cookie
func (s *Server) login(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	switch r.Method {
	case http.MethodPost:
		return s.loginPost(w, r, ctx)
	case http.MethodPut:
		return s.loginReset(w, r, ctx)
	case http.MethodDelete:
		auth.ClearSessionCookie(w, auth.CookieName(r.TLS != nil), nowFn())
		return nil, nil
	}
	return nil, NotImplemented(ctx, r.Method+" "+r.URL.Path)
}

func (s *Server) loginPost(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	userName, err := ctx.Request.Get("userName").RequiredString("userName")
	if err != nil {
		return nil, err
	}
	passwd, err := ctx.Request.Get("passwd").RequiredString("passwd")
	if err != nil {
		return nil, err
	}
	clientKey := clientIP(r)
	if throttleErr := s.throttle.Check(clientKey); throttleErr != nil {
		return nil, KeyError("passwd_wrong_max_time")
	}
	user, lookupErr := s.users.ByName(userName)
	if lookupErr != nil {
		s.throttle.Record(clientKey)
		return nil, KeyError("passwd_wrong")
	}
	if !auth.VerifyPassword(passwd, user.Passwd, s.cfg.Secret()) {
		s.throttle.Record(clientKey)
		return nil, KeyError("passwd_wrong")
	}
	// The frozen userService upgrades a legacy MD5 digest on successful login.
	if auth.NeedsRehash(user.Passwd) {
		if hash, hashErr := auth.HashPasswordDefault(passwd); hashErr == nil {
			if setErr := s.users.SetPassword(user.ID, hash); setErr == nil {
				user.Passwd = hash
			}
		}
	}
	session := auth.SessionCookie(s.cfg.Secret(), user)
	name := auth.CookieName(r.TLS != nil)
	if err := auth.SetSessionCookie(w, s.cfg.Secret(), name, session, s.cfg.Expires(), nowFn()); err != nil {
		return nil, err
	}
	return publicUser(user), nil
}

func (s *Server) loginReset(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	userName, err := ctx.Request.Get("userName").RequiredString("userName")
	if err != nil {
		return nil, err
	}
	key, err := ctx.Request.Get("key").RequiredString("key")
	if err != nil {
		return nil, err
	}
	if !constantTimeTextEqual(key, s.cfg.Secret()) {
		return nil, KeyError("key_wrong")
	}
	user, lookupErr := s.users.ByName(trimSpace(userName))
	if lookupErr != nil {
		return nil, lookupErr
	}
	if passwordArg := ctx.Request.Get("passwd"); passwordArg.Present() {
		hash, hashErr := auth.HashPasswordDefault(trimSpace(passwordArg.String()))
		if hashErr != nil {
			return nil, hashErr
		}
		return nil, s.users.SetPassword(user.ID, hash)
	}
	generated := config.GeneratePassword(8)
	hash, hashErr := auth.HashPasswordDefault(generated)
	if hashErr != nil {
		return nil, hashErr
	}
	if setErr := s.users.SetPassword(user.ID, hash); setErr != nil {
		return nil, setErr
	}
	return generated, nil
}

// publicUser renders the user object the frozen API returns: passwd and
// sqlVersion removed.
func publicUser(user auth.UserRecord) map[string]any {
	result := map[string]any{
		"id":       user.ID,
		"userName": user.UserName,
	}
	return result
}
