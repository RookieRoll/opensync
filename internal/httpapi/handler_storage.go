package httpapi

import (
	"net/http"

	"taosync/internal/engines"
)

// storage is controller/jobController.Storage. Every frozen action is routed
// here; an unknown action is reported instead of falling through to a mount add.
func (s *Server) storageHandler(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	switch r.Method {
	case http.MethodGet:
		return s.storageGet(r, ctx)
	case http.MethodPost:
		return s.storagePost(r, ctx)
	case http.MethodPut:
		return nil, s.engines.UpdateMount(r.Context(), ctx.Request.Map())
	case http.MethodDelete:
		mountID, err := ctx.Request.Get("id").Int()
		if err != nil {
			return nil, err
		}
		return nil, s.engines.RemoveMount(r.Context(), mountID)
	}
	return nil, NotImplemented(ctx, "storage "+r.Method+" /svr/storage")
}

// storageGet is Storage.get: the directory pickers, the driver list, or the
// engine's directory rows.
func (s *Server) storageGet(r *http.Request, ctx *Context) (any, error) {
	if action, present := ctx.Request.Get("action").Str(); present {
		switch action {
		case "localBrowse":
			path, _ := ctx.Request.Get("path").Str()
			return engines.LocalBrowse(path)
		case "smbDiscover":
			return engines.SMBDiscover()
		}
		return nil, Errorf("unknown storage action")
	}
	if ctx.Request.Has("types") {
		return engines.SupportedDrivers(), nil
	}
	engineID, err := ctx.Request.Get("engineId").Int()
	if err != nil {
		return nil, err
	}
	return s.engines.MountList(r.Context(), engineID)
}

// storagePost is Storage.post's action dispatch, in the frozen order.
func (s *Server) storagePost(r *http.Request, ctx *Context) (any, error) {
	action, present := ctx.Request.Get("action").Str()
	if !present {
		_, err := s.engines.AddMount(r.Context(), ctx.Request.Map())
		return nil, err
	}
	switch action {
	case "aliyunAuthStart":
		engineID, err := ctx.Request.Get("engineId").Int()
		if err != nil {
			return nil, err
		}
		return s.engines.AliyunAuthStart(r.Context(), engineID)
	case "aliyunAuthPoll":
		engineID, err := ctx.Request.Get("engineId").Int()
		if err != nil {
			return nil, err
		}
		handle, err := ctx.Request.Get("handle").RequiredString("handle")
		if err != nil {
			return nil, err
		}
		return s.engines.AliyunAuthPoll(r.Context(), engineID, handle)
	case "sftpTest":
		return s.engines.SFTPProbe(r.Context(), ctx.Request.Map())
	case "sftpBrowse":
		return s.engines.SFTPBrowse(r.Context(), ctx.Request.Map())
	case "aliyunBrowse":
		return s.engines.AliyunBrowse(r.Context(), ctx.Request.Map(), false)
	case "aliyunMkdir":
		return s.engines.AliyunBrowse(r.Context(), ctx.Request.Map(), true)
	case "remoteBrowse":
		return s.engines.RemoteFolder(r.Context(), ctx.Request.Map(), false)
	case "remoteMkdir":
		return s.engines.RemoteFolder(r.Context(), ctx.Request.Map(), true)
	case "fileList", "fileMove", "fileRename", "fileTask", "fileCancel":
		return s.engines.CloudFileOperation(r.Context(), ctx.Request.Map())
	case "smbShares":
		return s.engines.SMBShares(ctx.Request.Map())
	}
	return nil, Errorf("unknown storage action")
}
