package httpapi

import (
	"net/http"
	"strings"
	"unicode"

	"opensync/internal/auth"
)

// user implements controller/systemController.User.
//
//	GET /svr/user -> current user
//	PUT /svr/user {userName} | {passwd, oldPasswd}
func (s *Server) user(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	switch r.Method {
	case http.MethodGet:
		return s.userObject(*ctx.User), nil
	case http.MethodPut:
		if ctx.Request.Has("userName") {
			return s.renameUser(w, r, ctx)
		}
		return s.changePassword(ctx)
	}
	return nil, NotImplemented(ctx, r.Method+" "+r.URL.Path)
}

func (s *Server) userObject(user auth.UserRecord) map[string]any {
	// The frozen GET /svr/user returns the cached row minus passwd and sqlVersion;
	// createTime is present when the row carries it, so read it back.
	created, _ := s.usersCreateTime(user.ID)
	object := map[string]any{"id": user.ID, "userName": user.UserName}
	if created != nil {
		object["createTime"] = *created
	}
	return object
}

func (s *Server) renameUser(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	userName, err := ctx.Request.Get("userName").RequiredString("userName")
	if err != nil {
		return nil, err
	}
	cleaned := strings.TrimSpace(userName)
	if !validUserName(cleaned) {
		return nil, KeyError("invalid_username")
	}
	if err := s.users.SetName(ctx.User.ID, cleaned); err != nil {
		if err == auth.ErrSameExists {
			return nil, KeyError("same_exists")
		}
		return nil, err
	}
	renamed, err := s.users.ByID(ctx.User.ID)
	if err != nil {
		return nil, err
	}
	// Renaming changes sv, so the old cookie stops validating; the frozen code
	// re-signs it unless the caller authenticated with an API key.
	if r.Header.Get("Authorization") == "" {
		session := auth.SessionCookie(s.cfg.Secret(), renamed)
		if err := auth.SetSessionCookie(w, s.cfg.Secret(), auth.CookieName(r.TLS != nil),
			session, s.cfg.Expires(), nowFn()); err != nil {
			return nil, err
		}
	}
	return s.userObject(renamed), nil
}

func (s *Server) changePassword(ctx *Context) (any, error) {
	passwd, err := ctx.Request.Get("passwd").RequiredString("passwd")
	if err != nil {
		return nil, err
	}
	oldPasswd, err := ctx.Request.Get("oldPasswd").RequiredString("oldPasswd")
	if err != nil {
		return nil, err
	}
	// userService.editPasswd counts failures per user, not per client IP.
	clientKey := "user:" + itoa(ctx.User.ID)
	if throttleErr := s.throttle.Check(clientKey); throttleErr != nil {
		return nil, KeyError("passwd_wrong_max_time")
	}
	current, err := s.users.ByID(ctx.User.ID)
	if err != nil {
		return nil, err
	}
	if !auth.VerifyPassword(oldPasswd, current.Passwd, s.cfg.Secret()) {
		s.throttle.Record(clientKey)
		return nil, KeyError("passwd_wrong")
	}
	hash, err := auth.HashPasswordDefault(passwd)
	if err != nil {
		return nil, err
	}
	return nil, s.users.SetPassword(ctx.User.ID, hash)
}

// validUserName is userService.editUserName's validation: non-empty, at most 64
// characters, no control characters and no DEL.
func validUserName(name string) bool {
	if name == "" || len([]rune(name)) > 64 {
		return false
	}
	for _, ch := range name {
		if ch < 32 || ch == 127 || unicode.IsControl(ch) {
			return false
		}
	}
	return true
}
