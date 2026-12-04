package httpapi

import "net/http"

// engine is controller/jobController.OpenList.
//
//	GET    /svr/openlist?openlistId&path -> openlistService.getChildPath
//	GET    /svr/openlist             -> openlistService.getClientList
//	POST   /svr/openlist {action:mkdir} -> openlistService.createDirectory
//	POST   /svr/openlist             -> openlistService.addClient
//	PUT    /svr/openlist             -> openlistService.updateClient
//	DELETE /svr/openlist {id}        -> openlistService.removeClient
//
// The API uses OpenList names for routes and request/response fields.
func (s *Server) engine(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	switch r.Method {
	case http.MethodGet:
		if ctx.Request.Has("openlistId") && ctx.Request.Has("path") {
			openlistID, err := ctx.Request.Get("openlistId").Int()
			if err != nil {
				return nil, err
			}
			path, _ := ctx.Request.Get("path").Str()
			return s.engines.ChildPath(r.Context(), openlistID, path)
		}
		return s.engines.List(r.Context())
	case http.MethodPost:
		if action, ok := ctx.Request.Get("action").Str(); ok && action == "mkdir" {
			openlistID, err := ctx.Request.Get("openlistId").Int()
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
			return s.engines.CreateDirectory(r.Context(), openlistID, parent, name)
		}
		_, err := s.engines.Add(r.Context(), ctx.Request.Map())
		return nil, err
	case http.MethodPut:
		return nil, s.engines.Update(r.Context(), ctx.Request.Map())
	case http.MethodDelete:
		openlistID, err := ctx.Request.Get("id").Int()
		if err != nil {
			return nil, err
		}
		return nil, s.engines.Remove(openlistID)
	}
	return nil, NotImplemented(ctx, "engine "+r.Method+" /svr/openlist")
}
