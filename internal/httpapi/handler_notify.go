package httpapi

import "net/http"

// notify is controller/notifyController.Notify.
//
//	GET    /svr/notify               -> notifyService.getNotifyList
//	POST   /svr/notify {notify}      -> add ({"enable"} present) or test send
//	PUT    /svr/notify               -> enable toggle ({"notifyId"}) or edit
//	DELETE /svr/notify {notifyId}    -> notifyService.deleteNotify
func (s *Server) notify(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	switch r.Method {
	case http.MethodGet:
		return s.notifySvc.List(false)
	case http.MethodPost:
		payload, err := ctx.Request.Get("notify").Object()
		if err != nil {
			return nil, err
		}
		if payload["enable"] != nil {
			if _, present := payload["enable"]; present {
				return nil, s.notifySvc.Add(payload)
			}
		}
		return nil, s.notifySvc.Test(r.Context(), payload, ctx.Text("notify_test_msg"))
	case http.MethodPut:
		if ctx.Request.Has("notifyId") {
			notifyID, err := ctx.Request.Get("notifyId").Int()
			if err != nil {
				return nil, err
			}
			enable, err := ctx.Request.Get("enable").Int()
			if err != nil {
				return nil, err
			}
			return nil, s.notifySvc.SetEnabled(notifyID, enable)
		}
		payload, err := ctx.Request.Get("notify").Object()
		if err != nil {
			return nil, err
		}
		return nil, s.notifySvc.Edit(payload)
	case http.MethodDelete:
		notifyID, err := ctx.Request.Get("notifyId").Int()
		if err != nil {
			return nil, err
		}
		return nil, s.notifySvc.Delete(notifyID)
	}
	return nil, NotImplemented(ctx, "notify "+r.Method+" /svr/notify")
}
