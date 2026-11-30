package httpapi

import "net/http"

// notify is controller/notifyController.Notify.
//
//	GET    /svr/notify               -> notifyMapper.getNotifyList()
//	PUT    /svr/notify               -> enable toggle (implemented) / edit (not implemented)
//	DELETE /svr/notify {notifyId}    -> notifyMapper.deleteNotify
//	POST   /svr/notify {notify}      -> add or test (not implemented: providers are W4)
func (s *Server) notify(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	switch r.Method {
	case http.MethodGet:
		return s.notifyList()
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
			return nil, s.notifySetEnabled(notifyID, enable)
		}
		return nil, NotImplemented(ctx, "notify edit")
	case http.MethodDelete:
		notifyID, err := ctx.Request.Get("notifyId").Int()
		if err != nil {
			return nil, err
		}
		return nil, s.notifyRemove(notifyID)
	}
	return nil, NotImplemented(ctx, "notify "+r.Method+" /svr/notify")
}

// notifyList is notifyMapper.getNotifyList(false).
func (s *Server) notifyList() (any, error) {
	rows, err := s.store.QueryRows("select * from notify")
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []map[string]any{}
	}
	return rows, nil
}

func (s *Server) notifySetEnabled(id, enable int64) error {
	_, err := s.store.Exec("update notify set enable=? where id=?", enable, id)
	return err
}

func (s *Server) notifyRemove(id int64) error {
	_, err := s.store.Exec("delete from notify where id=?", id)
	return err
}
