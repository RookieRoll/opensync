package httpapi

import (
	"crypto/subtle"
	"database/sql"
	"net"
	"net/http"
	"strconv"
	"strings"
)

func trimSpace(value string) string { return strings.TrimSpace(value) }

func itoa(value int64) string { return strconv.FormatInt(value, 10) }

func constantTimeTextEqual(left, right string) bool {
	return subtle.ConstantTimeCompare([]byte(left), []byte(right)) == 1
}

// clientIP is Tornado's request.remote_ip: the peer address of the connection.
// The frozen application does not trust proxy headers, and neither does this one.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// executionKeyAllowed reports whether the request is the one action the execution
// API key authorises (controller/jobController.Job.authenticated_user):
// PUT /svr/job with a JSON body of exactly {"pause": null, "id": ...}.
func (s *Server) executionKeyAllowed(r *http.Request) bool {
	if r.Method != http.MethodPut || r.URL.Path != "/svr/job" {
		return false
	}
	payload, err := ParseRequest(r)
	if err != nil {
		return false
	}
	raw, present := payload.Raw("pause")
	if !present || raw != nil {
		return false
	}
	for _, key := range payload.Keys() {
		if key != "pause" && key != "id" {
			return false
		}
	}
	return true
}

// usersCreateTime reads user_list.createTime for one row.
func (s *Server) usersCreateTime(id int64) (*int64, error) {
	var created sql.NullInt64
	err := s.store.DB().QueryRow("select createTime from user_list where id=?", id).Scan(&created)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if !created.Valid {
		return nil, nil
	}
	value := created.Int64
	return &value, nil
}
