package auth

import (
	"crypto/subtle"
	"database/sql"
	"errors"
	"net/http"
	"sync"
	"time"
)

// User is one user_list row without the password digest.
type User struct {
	ID       int64  `json:"id"`
	UserName string `json:"userName"`
	CreateTime int64 `json:"createTime"`
}

// UserRecord is a full user_list row, including the stored digest.
type UserRecord struct {
	ID       int64
	UserName string
	Passwd   string
}

// UserStore reads and writes user_list. The frozen userMapper caches rows in
// memory; this implementation reads them every time (SQLite reads are cheap and
// the cache only existed to avoid a connection per call).
type UserStore struct {
	db  *sql.DB
	mu  sync.Mutex
	now func() time.Time
}

// NewUserStore wraps a database handle.
func NewUserStore(db *sql.DB) *UserStore {
	return &UserStore{db: db, now: time.Now}
}

// ByName returns the user with that name.
func (s *UserStore) ByName(name string) (UserRecord, error) {
	return s.one("select id, userName, passwd from user_list where userName = ?", name)
}

// ByID returns the user with that id.
func (s *UserStore) ByID(id int64) (UserRecord, error) {
	return s.one("select id, userName, passwd from user_list where id = ?", id)
}

// Primary returns the oldest user row (userMapper.getPrimaryUser).
func (s *UserStore) Primary() (UserRecord, error) {
	return s.one("select id, userName, passwd from user_list order by id asc limit 1")
}

func (s *UserStore) one(query string, args ...any) (UserRecord, error) {
	var user UserRecord
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.db.QueryRow(query, args...).Scan(&user.ID, &user.UserName, &user.Passwd)
	if errors.Is(err, sql.ErrNoRows) {
		return user, ErrUserNotFound
	}
	return user, err
}

// SetPassword stores a new digest.
func (s *UserStore) SetPassword(id int64, passwd string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec("update user_list set passwd = ? where id = ?", passwd, id)
	return err
}

// SetName renames the user, rejecting a duplicate name the way
// userMapper.editUserName does.
func (s *UserStore) SetName(id int64, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var duplicates int
	if err := s.db.QueryRow("select count(*) from user_list where userName = ? and id <> ?",
		name, id).Scan(&duplicates); err != nil {
		return err
	}
	if duplicates > 0 {
		return ErrSameExists
	}
	_, err := s.db.Exec("update user_list set userName = ? where id = ?", name, id)
	return err
}

// Sessions resolves a session cookie and API keys into the current user.
type Sessions struct {
	Users     *UserStore
	Secret    string
	ExpiresAt func() int
	Now       func() time.Time
}

// ResolveCookie validates the signed session cookie of req and returns the user.
// It mirrors resolveSessionUser: id, userName and sv must all still match, so a
// password change (which changes the digest inside sv) invalidates old cookies.
func (s *Sessions) ResolveCookie(req *http.Request) (UserRecord, bool) {
	name := CookieName(req.TLS != nil)
	cookie, err := req.Cookie(name)
	if err != nil {
		return UserRecord{}, false
	}
	raw, err := VerifyCookie(s.Secret, name, cookie.Value, s.ExpiresAt(), s.clock())
	if err != nil {
		return UserRecord{}, false
	}
	session, err := UnmarshalSession(raw)
	if err != nil {
		return UserRecord{}, false
	}
	record, err := s.Users.ByID(session.ID)
	if err != nil {
		return UserRecord{}, false
	}
	if record.UserName != session.UserName {
		return UserRecord{}, false
	}
	if subtle.ConstantTimeCompare([]byte(session.SV),
		[]byte(SessionVersion(s.Secret, record.ID, record.UserName, record.Passwd))) != 1 {
		return UserRecord{}, false
	}
	return record, true
}

// ResolveAPIKey validates an Authorization header value against the scoped key
// table and returns the user it belongs to.
func (s *Sessions) ResolveAPIKey(key, scope string) (UserRecord, bool) {
	table, ok := APIKeyTable(scope)
	if !ok || !ValidateKeyShape(scope, key) {
		return UserRecord{}, false
	}
	s.Users.mu.Lock()
	var (
		id     int64
		name   string
		digest string
	)
	err := s.Users.db.QueryRow("select u.id, u.userName, k.digest from "+table+
		" k join user_list u on k.userId=u.id where k.slot=1").Scan(&id, &name, &digest)
	s.Users.mu.Unlock()
	if err != nil {
		return UserRecord{}, false
	}
	if !KeysEqual(KeyDigest(key), digest) {
		return UserRecord{}, false
	}
	record, err := s.Users.ByID(id)
	if err != nil || record.UserName != name {
		return UserRecord{}, false
	}
	return record, true
}

// APIKeyEnabled reports whether the scope currently has a key row.
func (s *Sessions) APIKeyEnabled(scope string) (bool, error) {
	table, ok := APIKeyTable(scope)
	if !ok {
		return false, ErrUnknownAPIKeyScope
	}
	s.Users.mu.Lock()
	defer s.Users.mu.Unlock()
	var count int
	err := s.Users.db.QueryRow("select count(*) from "+table+" where slot=1").Scan(&count)
	return count > 0, err
}

// ErrUnknownAPIKeyScope is G('api_key_unknown_action') for an invalid scope.
var ErrUnknownAPIKeyScope = errors.New("api_key_unknown_action")

// DefaultNow is used where a clock is optional.
func DefaultNow() time.Time { return time.Now() }

func (s *Sessions) clock() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// SessionCookie builds the payload written at login.
func SessionCookie(secret string, user UserRecord) SessionUser {
	return SessionUser{
		ID:       user.ID,
		UserName: user.UserName,
		SV:       SessionVersion(secret, user.ID, user.UserName, user.Passwd),
	}
}
