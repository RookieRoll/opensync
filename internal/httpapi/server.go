package httpapi

import (
	"errors"
	"log"
	"net/http"
	"os"

	"taosync/internal/auth"
	"taosync/internal/config"
	"taosync/internal/engines"
	"taosync/internal/jobs"
	"taosync/internal/notify"
	"taosync/internal/programupdate"
	"taosync/internal/repository"
	"taosync/internal/settings"
)

// Server wires the frozen route table onto an http.Handler.
type Server struct {
	cfg       *config.Config
	store     *repository.Store
	languages *settings.LanguageStore
	users     *auth.UserStore
	sessions  *auth.Sessions
	throttle  *auth.PasswordThrottle
	logger    *log.Logger
	https     HTTPSController
	static    http.Handler
	engines   *engines.Service
	notifySvc *notify.Service
	update    *programupdate.Service
	mux       *http.ServeMux
	// job domain (internal/jobs) use cases
	jobs   *jobs.Service
	groups *jobs.Groups
	links  *jobs.Links
	tasks  *jobs.Tasks
}

// Deps are the collaborators the HTTP layer needs.
type Deps struct {
	Config    *config.Config
	Store     *repository.Store
	Languages *settings.LanguageStore
	Logger    *log.Logger
	// HTTPS is the TLS settings controller (see tls.go).
	HTTPS HTTPSController
	// Static serves the embedded SPA.
	Static http.Handler
	// Scheduler drives job timing and run admission (internal/scheduler).
	Scheduler jobs.Scheduler
	// Engines, Notify and Update are optional overrides; tests use them to
	// point the use-case layer at a synthetic HTTP peer.
	Engines *engines.Service
	Notify  *notify.Service
	Update  *programupdate.Service
}

// New builds the server. Routes are registered on a Go 1.22 pattern mux, which
// keeps the frozen route list in one readable block.
func New(deps Deps) *Server {
	users := auth.NewUserStore(deps.Store.DB())
	engineService := deps.Engines
	if engineService == nil {
		engineService = engines.New(deps.Store, deps.Config.Secret())
		engineService.SetAuthServer(deps.Config.Str(config.ConfigKeyAliyunAuthServer))
	}
	notifyService := deps.Notify
	if notifyService == nil {
		notifyService = notify.New(deps.Store, nil)
	}
	updateService := deps.Update
	if updateService == nil {
		updateService = programupdate.New(programupdate.Options{
			Version:    buildVersion,
			UpdateDir:  os.Getenv("TAO_UPDATE_DIR"),
			ChannelDir: os.Getenv("TAO_UPDATE_CHANNEL"),
		})
	}
	s := &Server{
		cfg:       deps.Config,
		store:     deps.Store,
		languages: deps.Languages,
		users:     users,
		throttle:  auth.NewPasswordThrottle(),
		logger:    deps.Logger,
		https:     deps.HTTPS,
		static:    deps.Static,
		engines:   engineService,
		notifySvc: notifyService,
		update:    updateService,
		sessions: &auth.Sessions{
			Users:     users,
			Secret:    deps.Config.Secret(),
			ExpiresAt: deps.Config.Expires,
		},
		mux: http.NewServeMux(),
	}
	service := jobs.New(deps.Store, deps.Scheduler)
	s.jobs = service
	s.groups = jobs.NewGroups(deps.Store, deps.Scheduler)
	s.links = jobs.NewLinks(deps.Store)
	s.tasks = jobs.NewTasks(deps.Store, deps.Scheduler)
	s.routes()
	return s
}

// Handler returns the composed handler (API + static SPA).
func (s *Server) Handler() http.Handler { return s.mux }

// LanguageStore exposes the language state (used by cmd/taosync logging).
func (s *Server) LanguageStore() *settings.LanguageStore { return s.languages }

// routes registers every path from main.make_app. The two catch-all entries of the
// frozen application (MainIndex and StaticFileHandler) become serveStatic.
func (s *Server) routes() {
	s.mux.HandleFunc("/svr/noAuth/login", s.handle(s.login, noAuthRoute))
	s.mux.HandleFunc("/svr/user", s.handle(s.user, sessionRoute))
	s.mux.HandleFunc("/svr/settings", s.handle(s.settings, sessionRoute))
	s.mux.HandleFunc("/svr/settings/https", s.handle(s.httpsSettings, sessionRoute))
	s.mux.HandleFunc("/svr/settings/api-key", s.handle(s.apiKeySettings, sessionRoute))
	s.mux.HandleFunc("/svr/settings/update", s.handle(s.updateInfo, sessionRoute))
	s.mux.HandleFunc("/svr/settings/update/check", s.handle(s.updateCheck, sessionRoute))
	s.mux.HandleFunc("/svr/settings/update/releases", s.handle(s.updateReleases, sessionRoute))
	s.mux.HandleFunc("/svr/settings/update/online", s.handle(s.onlineUpdate, sessionRoute))
	s.mux.HandleFunc("/svr/settings/update/online/install", s.handle(s.retiredAndroidInstall, sessionRoute))
	s.mux.HandleFunc("/svr/settings/update/online/package", s.handle(s.onlineUpdatePackage, sessionRoute))
	s.mux.HandleFunc("/svr/settings/update/upload", s.handle(s.programUpload, sessionRoute))
	s.mux.HandleFunc("/svr/language", s.handle(s.language, sessionRoute))
	s.mux.HandleFunc("/svr/alist", s.handle(s.engine, sessionRoute))
	s.mux.HandleFunc("/svr/storage", s.handle(s.storageHandler, sessionRoute))
	s.mux.HandleFunc("/svr/job", s.handle(s.job, jobRoute))
	s.mux.HandleFunc("/svr/job/groups", s.handle(s.jobGroups, sessionRoute))
	s.mux.HandleFunc("/svr/job/links", s.handle(s.jobLinks, sessionRoute))
	s.mux.HandleFunc("/svr/notify", s.handle(s.notify, sessionRoute))
	s.mux.HandleFunc("/", s.serveStatic)
}

// routeMode says which credentials a route accepts.
type routeMode int

const (
	// noAuthRoute is /svr/noAuth/*: no session needed, but a presented
	// Authorization header is still validated (frozen handle_request).
	noAuthRoute routeMode = iota
	// sessionRoute needs a session cookie or a general API key.
	sessionRoute
	// jobRoute additionally accepts the execution key for the manual trigger.
	jobRoute
)

// handlerFunc is one method dispatch. It returns the envelope data, or an error.
// A handler that must set the cookie itself writes it before returning.
type handlerFunc func(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error)

// Context carries the per-request state the frozen handle_request injected.
type Context struct {
	Request  *Request
	User     *auth.UserRecord
	Lang     string
	Language *settings.LanguageStore
}

// Text resolves a locale key in the request language.
func (c *Context) Text(key string) string { return c.Language.Catalogue().Text(c.Lang, key) }

// Format resolves a locale key and fills its placeholders positionally, whichever
// style the message uses ("{url}" or "{}").
func (c *Context) Format(key string, positional ...any) string {
	return c.Language.Catalogue().FormatPositional(c.Lang, key, positional...)
}

// handle mirrors controller/baseController.handle_request: language isolation,
// identity, payload parsing, envelope writing and error translation.
func (s *Server) handle(fn handlerFunc, mode routeMode) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := &Context{
			Lang:     s.languages.Catalogue().Normalize(r.Header.Get("Accept-Language")),
			Language: s.languages,
		}
		authorization := r.Header.Get("Authorization")

		if mode != noAuthRoute || authorization != "" {
			user, outcome := s.authenticate(r, mode, authorization)
			switch outcome {
			case authInvalidKey:
				WriteHTTPFailure(w, http.StatusUnauthorized, ctx.Text("api_key_invalid"))
				return
			case authNoSession:
				s.writeSessionExpired(w, r, ctx)
				return
			}
			ctx.User = &user
		}

		payload, err := ParseRequest(r)
		if err != nil {
			WriteFailure(w, ctx.Text("lost_part"))
			return
		}
		payload.Set("__lang", ctx.Lang)
		ctx.Request = payload

		data, err := fn(w, r, ctx)
		if err != nil {
			if IsHandled(err) {
				return
			}
			WriteFailure(w, s.errorText(ctx, err))
			return
		}
		WriteData(w, data)
	}
}

// authOutcome classifies the credential check.
type authOutcome int

const (
	authOK authOutcome = iota
	authNoSession
	authInvalidKey
)

// authenticate applies the frozen precedence: an Authorization header is always
// tried first and its failure fails the request; otherwise the session cookie.
func (s *Server) authenticate(r *http.Request, mode routeMode, authorization string) (auth.UserRecord, authOutcome) {
	if authorization != "" {
		if user, ok := s.sessions.ResolveAPIKey(authorization, auth.ScopeGeneral); ok {
			return user, authOK
		}
		if mode == jobRoute {
			// controller/jobController.Job.authenticated_user: the execution key may
			// only trigger a manual run, i.e. PUT /svr/job with exactly {pause:null, id}.
			if allowed := s.executionKeyAllowed(r); allowed {
				if user, ok := s.sessions.ResolveAPIKey(authorization, auth.ScopeExecute); ok {
					return user, authOK
				}
			}
		}
		return auth.UserRecord{}, authInvalidKey
	}
	if mode == noAuthRoute {
		return auth.UserRecord{}, authOK
	}
	user, ok := s.sessions.ResolveCookie(r)
	if !ok {
		return auth.UserRecord{}, authNoSession
	}
	return user, authOK
}

// writeSessionExpired emits the business 401 with HTTP 200 (frozen _unauthorized).
func (s *Server) writeSessionExpired(w http.ResponseWriter, r *http.Request, ctx *Context) {
	name := auth.CookieName(r.TLS != nil)
	_, cookieErr := r.Cookie(name)
	auth.ClearSessionCookie(w, name, nowFn())
	key := "sign_in"
	if cookieErr == nil {
		key = "login_expired"
	}
	WriteBusinessStatus(w, http.StatusUnauthorized, ctx.Text(key))
}

// errorText renders an error for the response body.
func (s *Server) errorText(ctx *Context, err error) string {
	var keyed interface{ LocaleKey() string }
	if errors.As(err, &keyed) {
		return ctx.Text(keyed.LocaleKey())
	}
	var business *BusinessError
	if errors.As(err, &business) {
		if business.Text != "" {
			return business.Text
		}
		if business.Key == settings.KeyNotImplemented {
			return business.Text
		}
		return ctx.Text(business.Key)
	}
	if s.logger != nil {
		s.logger.Printf("internal error: %v", err)
	}
	return err.Error()
}

// IsHandled reports an error whose HTTP response the handler already wrote.
func IsHandled(err error) bool {
	var marker handledError
	return errors.As(err, &marker)
}

// NotImplemented reports an action this build has not implemented yet. The text
// is produced here so callers carry the exact action that is missing.
func NotImplemented(ctx *Context, action string) error {
	return &BusinessError{
		Text: ctx.Format(settings.KeyNotImplemented, action),
	}
}

