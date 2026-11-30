package auth

import "errors"

// Sentinel errors mapped to locale keys by the HTTP layer.
var (
	// ErrTooManyAttempts is G('passwd_wrong_max_time').
	ErrTooManyAttempts = errors.New("passwd_wrong_max_time")
	// ErrWrongPassword is G('passwd_wrong').
	ErrWrongPassword = errors.New("passwd_wrong")
	// ErrUserNotFound is G('user_not_found').
	ErrUserNotFound = errors.New("user_not_found")
	// ErrKeyWrong is G('key_wrong'): the system secret did not match.
	ErrKeyWrong = errors.New("key_wrong")
	// ErrSameExists is G('same_exists').
	ErrSameExists = errors.New("same_exists")
	// ErrInvalidUserName is G('invalid_username').
	ErrInvalidUserName = errors.New("invalid_username")
)
