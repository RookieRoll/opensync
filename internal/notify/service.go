// Package notify is the Go peer of service/notify. It owns the provider
// catalogue behind /svr/notify, the frozen validation rules and the nine
// delivery methods (custom webhook, ServerChan, DingTalk, WeCom, Lark, templated
// custom request, Bark, pushPlus, PushDeer).
package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// Error carries a locale key - or a literal provider diagnostic - to the HTTP
// layer. httpapi translates a key it knows and passes unknown text through,
// which is exactly how the frozen "raise Exception(text)" reached the client.
type Error struct{ Key string }

func (e *Error) Error() string { return e.Key }

// LocaleKey lets httpapi resolve the message in the request language.
func (e *Error) LocaleKey() string { return e.Key }

func fail(key string) error { return &Error{Key: key} }

// Store is the row access the service needs; repository.Store satisfies it.
type Store interface {
	QueryRows(query string, args ...any) ([]map[string]any, error)
	Exec(query string, args ...any) (int64, error)
	Insert(query string, args ...any) (int64, error)
}

// editFields are the notify columns an edit may carry, in the frozen order.
var editFields = []string{"enable", "method", "params", "onlyFailed", "remark"}

// Service is the notification use-case layer.
type Service struct {
	store  Store
	client *http.Client
}

// New builds the service. A nil client gets the frozen (10s connect, 30s read)
// budget expressed as one overall deadline.
func New(store Store, client *http.Client) *Service {
	if client == nil {
		client = &http.Client{Timeout: 40 * time.Second}
	}
	return &Service{store: store, client: client}
}

// SetClient replaces the HTTP client (tests point it at httptest).
func (s *Service) SetClient(client *http.Client) {
	if client != nil {
		s.client = client
	}
}

// List is notifyService.getNotifyList: every row, or only the enabled ones.
// The frozen query carries no ORDER BY, so SQLite's rowid order is kept.
func (s *Service) List(onlyEnabled bool) ([]map[string]any, error) {
	query := "select * from notify"
	if onlyEnabled {
		query += " where enable = 1"
	}
	rows, err := s.store.QueryRows(query)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []map[string]any{}
	}
	return rows, nil
}

// Add is notifyService.addNewNotify.
func (s *Service) Add(payload map[string]any) error {
	if err := validate(payload); err != nil {
		return err
	}
	values := map[string]any{
		"enable":     payload["enable"],
		"method":     payload["method"],
		"params":     payload["params"],
		"onlyFailed": 0,
		"remark":     nil,
	}
	for _, key := range editFields {
		if value, ok := payload[key]; ok {
			values[key] = value
		}
	}
	_, err := s.store.Insert("insert into notify(enable, method, params, onlyFailed, remark) "+
		"values (?, ?, ?, ?, ?)",
		values["enable"], values["method"], values["params"], values["onlyFailed"], values["remark"])
	return err
}

// Edit is notifyService.editNotify: only the fields the client sent are written,
// so an older client cannot blank the common fields it does not know about.
func (s *Service) Edit(payload map[string]any) error {
	if err := validate(payload); err != nil {
		return err
	}
	id, ok := intValue(payload["id"])
	if !ok {
		return fail("lost_part")
	}
	assignments := make([]string, 0, len(editFields))
	args := make([]any, 0, len(editFields)+1)
	for _, key := range editFields {
		value, present := payload[key]
		if !present {
			continue
		}
		assignments = append(assignments, key+"=?")
		args = append(args, value)
	}
	if len(assignments) == 0 {
		// The frozen statement would be a syntax error here; treating it as a
		// no-op keeps an id-only edit harmless (see NOTES-w8.md).
		return nil
	}
	args = append(args, id)
	_, err := s.store.Exec("update notify set "+strings.Join(assignments, ", ")+" where id=?", args...)
	return err
}

// SetEnabled is notifyService.updateNotifyStatus.
func (s *Service) SetEnabled(id int64, enable any) error {
	_, err := s.store.Exec("update notify set enable=? where id=?", enable, id)
	return err
}

// Delete is notifyService.deleteNotify.
func (s *Service) Delete(id int64) error {
	_, err := s.store.Exec("delete from notify where id=?", id)
	return err
}

// Test is notifyService.testNotify: deliver one message to the configured
// provider so a user can prove the settings work.
func (s *Service) Test(ctx context.Context, payload map[string]any, message string) error {
	return s.Send(ctx, payload, "opensync Test", message, false)
}

// Send dispatches one notification. needNotSync suppresses providers that opted
// out of pure "nothing changed" runs.
func (s *Service) Send(ctx context.Context, payload map[string]any, title, content string, needNotSync bool) error {
	params, err := parseParams(payload["params"])
	if err != nil {
		return err
	}
	if needNotSync && truthy(params["notSendNull"]) {
		return nil
	}
	method, _ := intValue(payload["method"])
	switch method {
	case 0:
		return s.sendCustom(ctx, params, title, content)
	case 1:
		return s.sendServerChan(ctx, params, title, content)
	case 2:
		return s.sendDingTalk(ctx, params, title, content)
	case 3:
		return s.sendWeCom(ctx, params, title, content)
	case 4:
		return s.sendLark(ctx, params, title, content)
	case 5:
		return s.sendTemplated(ctx, params, title, content)
	case 6:
		return s.sendBark(ctx, params, title, content)
	case 7:
		return s.sendPushPlus(ctx, params, title, content)
	case 8:
		return s.sendPushDeer(ctx, params, title, content)
	}
	return fail("Wrong method")
}

// validate is notifyService.validateNotify: only the templated methods carry
// enough structure to check before a delivery is attempted.
func validate(payload map[string]any) error {
	if onlyFailed, ok := payload["onlyFailed"]; ok && onlyFailed != nil {
		if number, isNumber := intValue(onlyFailed); !isNumber || (number != 0 && number != 1) {
			return fail("notify_invalid_only_failed")
		}
	}
	if remark, ok := payload["remark"]; ok && remark != nil {
		text, isText := remark.(string)
		if !isText {
			return fail("notify_invalid_remark")
		}
		payload["remark"] = nilIfBlank(strings.TrimSpace(text))
	}
	params, err := parseParams(payload["params"])
	if err != nil {
		return err
	}
	method, _ := intValue(payload["method"])
	switch method {
	case 5:
		return validateCustom(params)
	case 6:
		_, err := barkURL(params)
		return err
	case 7:
		_, err = pushPlusData(params, "", "")
		return err
	case 8:
		_, err = pushDeerURL(params)
		return err
	}
	return nil
}

// parseParams turns the stored JSON text into the provider settings object.
func parseParams(value any) (map[string]any, error) {
	text, isText := value.(string)
	if !isText {
		if object, isObject := value.(map[string]any); isObject {
			return object, nil
		}
		return nil, fail("lost_part")
	}
	var params map[string]any
	if err := json.Unmarshal([]byte(text), &params); err != nil {
		return nil, &Error{Key: err.Error()}
	}
	if params == nil {
		params = map[string]any{}
	}
	return params, nil
}

// intValue accepts the JSON number shapes and numeric strings.
func intValue(value any) (int64, bool) {
	switch typed := value.(type) {
	case int:
		return int64(typed), true
	case int64:
		return typed, true
	case float64:
		return int64(typed), true
	case json.Number:
		parsed, err := typed.Int64()
		return parsed, err == nil
	case bool:
		if typed {
			return 1, true
		}
		return 0, true
	case string:
		var parsed json.Number = json.Number(strings.TrimSpace(typed))
		value, err := parsed.Int64()
		return value, err == nil
	}
	return 0, false
}

// truthy mirrors the frozen "if params['notSendNull']" check.
func truthy(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case nil:
		return false
	}
	number, ok := intValue(value)
	return ok && number != 0
}

// text reads a string setting, treating null and absent as empty.
func text(value any) string {
	if value == nil {
		return ""
	}
	if typed, ok := value.(string); ok {
		return typed
	}
	return ""
}

func nilIfBlank(value string) any {
	if value == "" {
		return nil
	}
	return value
}

// isSuccess reports a 2xx delivery.
func isSuccess(status int) bool { return status >= 200 && status < 300 }
