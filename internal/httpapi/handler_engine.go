package httpapi

import "net/http"

// engine is controller/jobController.Alist.
//
//	GET    /svr/alist?alistId&path -> alistService.getChildPath
//	GET    /svr/alist             -> alistService.getClientList
//	POST   /svr/alist {action:mkdir} -> alistService.createDirectory
//	POST   /svr/alist             -> alistService.addClient
//	PUT    /svr/alist             -> alistService.updateClient
//	DELETE /svr/alist {id}        -> alistService.removeClient
//
// The route, the alist_list table and the request/response field names keep the
// historical spelling; only the Go types say OpenList.
func (s *Server) engine(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	switch r.Method {
	case http.MethodGet:
		if ctx.Request.Has("alistId") && ctx.Request.Has("path") {
			alistID, err := ctx.Request.Get("alistId").Int()
			if err != nil {
				return nil, err
			}
			path, _ := ctx.Request.Get("path").Str()
			return s.engines.ChildPath(r.Context(), alistID, path)
		}
		return s.engines.List(r.Context())
	case http.MethodPost:
		if action, ok := ctx.Request.Get("action").Str(); ok && action == "mkdir" {
			alistID, err := ctx.Request.Get("alistId").Int()
			if err != nil {
				return nil, err
			}
			parent, err := ctx.Request.Get("parent").RequiredString("parent")
			if err != nil {
				return nil, err
			}
			name, err := ctx.Request.Get("name").RequiredString("name")
			if err != nil {
				return nil, err
			}
			return s.engines.CreateDirectory(r.Context(), alistID, parent, name)
		}
		_, err := s.engines.Add(r.Context(), ctx.Request.Map())
		return nil, err
	case http.MethodPut:
		return nil, s.engines.Update(r.Context(), ctx.Request.Map())
	case http.MethodDelete:
		alistID, err := ctx.Request.Get("id").Int()
		if err != nil {
			return nil, err
		}
		return nil, s.engines.Remove(alistID)
	}
	return nil, NotImplemented(ctx, "engine "+r.Method+" /svr/alist")
}
