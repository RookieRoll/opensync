package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// Frozen endpoint constants.
const (
	pushPlusURL         = "https://www.pushplus.plus/send"
	defaultPushDeerURL  = "https://api2.pushdeer.com/message/push"
)

var (
	pushPlusTemplates = []string{"html", "txt", "json", "markdown", "cloudMonitor", "jenkins", "route", "pay"}
	pushPlusChannels  = []string{"wechat", "webhook", "cp", "mail", "sms"}
	customMethods     = []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD"}
	customContentType = []string{"application/json", "application/x-www-form-urlencoded", "text/plain"}
	// tokenPattern is custom.py's TOKENS: placeholders replaced by title/content.
	tokenPattern = regexp.MustCompile(`\$(title|content)\b`)
	serverChan   = regexp.MustCompile(`^sctp(\d+)t`)
)

// lineBreakPattern is Python's str.splitlines() for header and body lines.
var lineBreakPattern = regexp.MustCompile("[\r\n]")

// sendCustom is notifyService method 0: a plain HTTP callback.
func (s *Service) sendCustom(ctx context.Context, params map[string]any, title, content string) error {
	method := strings.TrimSpace(text(params["method"]))
	if !contains(customMethods, method) {
		return fail("Method not supported")
	}
	values := map[string]any{titleName(params): title}
	if truthy(params["needContent"]) {
		values[contentName(params)] = content
	}
	var err error
	if method == http.MethodGet {
		target, buildErr := url.Parse(strings.TrimSpace(text(params["url"])))
		if buildErr != nil {
			return &Error{Key: buildErr.Error()}
		}
		query := target.Query()
		for _, key := range sortedKeys(values) {
			query.Set(key, sprint(values[key]))
		}
		target.RawQuery = query.Encode()
		err = s.deliver(ctx, http.MethodGet, target.String(), "", "", nil)
	} else {
		contentType := strings.TrimSpace(text(params["contentType"]))
		if contentType != "application/json" && contentType != "application/x-www-form-urlencoded" {
			return fail("ContentType not allowed")
		}
		if contentType == "application/json" {
			body, marshalErr := json.Marshal(values)
			if marshalErr != nil {
				return marshalErr
			}
			err = s.deliver(ctx, method, strings.TrimSpace(text(params["url"])), "application/json", string(body), nil)
		} else {
			form := url.Values{}
			for _, key := range sortedKeys(values) {
				form.Set(key, sprint(values[key]))
			}
			err = s.deliver(ctx, method, strings.TrimSpace(text(params["url"])),
				"application/x-www-form-urlencoded", form.Encode(), nil)
		}
	}
	return err
}

// sendServerChan is notifyService method 1.
func (s *Service) sendServerChan(ctx context.Context, params map[string]any, title, content string) error {
	sendKey := text(params["sendKey"])
	body := map[string]any{"title": title, "desp": content}
	endpoint := "https://sctapi.ftqq.com/" + sendKey + ".send"
	if strings.HasPrefix(sendKey, "sctp") {
		match := serverChan.FindStringSubmatch(sendKey)
		if match == nil {
			return fail("Invalid sendkey format for sctp")
		}
		endpoint = "https://" + match[1] + ".push.ft07.com/send/" + sendKey + ".send"
		body["tags"] = "opensync"
	}
	raw, err := s.postJSON(ctx, endpoint, body, map[string]string{
		"Content-Type": "application/json;charset=utf-8",
	})
	if err != nil {
		return err
	}
	if code, ok := numberField(raw, "code"); !ok || code != 0 {
		return &Error{Key: stringField(raw, "error")}
	}
	return nil
}

// sendDingTalk is notifyService method 2.
func (s *Service) sendDingTalk(ctx context.Context, params map[string]any, title, content string) error {
	raw, err := s.postJSON(ctx, strings.TrimSpace(text(params["url"])), map[string]any{
		"msgtype": "text",
		"text":    map[string]any{"content": title + "\n\n" + content},
	}, nil)
	if err != nil {
		return err
	}
	if code, ok := numberField(raw, "errcode"); !ok || code != 0 {
		return &Error{Key: stringField(raw, "errmsg")}
	}
	return nil
}

// sendWeCom is notifyService method 3: fetch the app token, then send.
func (s *Service) sendWeCom(ctx context.Context, params map[string]any, title, content string) error {
	tokenURL := "https://qyapi.weixin.qq.com/cgi-bin/gettoken?corpid=" + url.QueryEscape(text(params["corpid"])) +
		"&corpsecret=" + url.QueryEscape(text(params["corpsecret"]))
	token, err := s.getJSON(ctx, tokenURL)
	if err != nil {
		return err
	}
	accessToken := stringField(token, "access_token")
	if code, ok := numberField(token, "errcode"); !ok || code != 0 {
		return &Error{Key: "获取企业微信access_token失败: " + stringField(token, "errmsg")}
	}
	touser := text(params["touser"])
	if touser == "" {
		touser = "@all"
	}
	agentID := params["agentid"]
	raw, err := s.postJSON(ctx,
		"https://qyapi.weixin.qq.com/cgi-bin/message/send?access_token="+url.QueryEscape(accessToken),
		map[string]any{
			"touser":                 touser,
			"msgtype":                "text",
			"agentid":                agentID,
			"text":                   map[string]any{"content": title + "\n-------------------\n" + content},
			"safe":                   0,
			"enable_id_trans":        0,
			"enable_duplicate_check": 0,
		}, nil)
	if err != nil {
		return err
	}
	if code, ok := numberField(raw, "errcode"); !ok || code != 0 {
		return &Error{Key: "发送企业微信消息失败: " + stringField(raw, "errmsg")}
	}
	return nil
}

// sendLark is notifyService method 4.
func (s *Service) sendLark(ctx context.Context, params map[string]any, title, content string) error {
	raw, err := s.postJSON(ctx, strings.TrimSpace(text(params["url"])), map[string]any{
		"msg_type": "interactive",
		"card": map[string]any{
			"config":   map[string]any{"wide_screen_mode": true},
			"elements": []any{map[string]any{"tag": "markdown", "content": content}},
			"header": map[string]any{
				"template": "blue",
				"title":    map[string]any{"content": title, "tag": "plain_text"},
			},
		},
	}, nil)
	if err != nil {
		return err
	}
	if code, ok := numberField(raw, "code"); !ok || code != 0 {
		return &Error{Key: "Lark群机器人发送消息失败: " + stringField(raw, "msg")}
	}
	return nil
}

// sendTemplated is notifyService method 5: custom.send - a user-authored request
// whose URL, headers and body carry $title / $content placeholders.
func (s *Service) sendTemplated(ctx context.Context, params map[string]any, title, content string) error {
	if err := validateCustom(params); err != nil {
		return err
	}
	endpoint := tokenPattern.ReplaceAllStringFunc(strings.TrimSpace(text(params["url"])), func(match string) string {
		if match == "$title" {
			return quote(title)
		}
		return quote(content)
	})
	contentType := strings.TrimSpace(text(params["contentType"]))
	headers, err := fields(params["headers"], false)
	if err != nil {
		return err
	}
	header := http.Header{}
	for key, value := range headers {
		header.Set(strings.ToLower(key), sprint(value))
	}
	header.Set("content-type", contentType+"; charset=utf-8")

	body := text(params["body"])
	var payload string
	switch {
	case body == "":
		payload = ""
	case contentType == "text/plain":
		payload = render(body, title, content).(string)
	default:
		rendered, fieldsErr := fields(body, true)
		if fieldsErr != nil {
			return fieldsErr
		}
		values, _ := render(rendered, title, content).(map[string]any)
		if contentType == "application/json" {
			encoded, marshalErr := json.Marshal(values)
			if marshalErr != nil {
				return marshalErr
			}
			payload = string(encoded)
		} else {
			payload = encodeForm(values)
		}
	}
	return s.deliver(ctx, strings.TrimSpace(text(params["method"])), endpoint, "", payload, header)
}

// sendBark is notifyService method 6.
func (s *Service) sendBark(ctx context.Context, params map[string]any, title, content string) error {
	endpoint, err := barkURL(params)
	if err != nil {
		return err
	}
	body := map[string]any{"title": title, "body": content}
	for _, key := range []string{"group", "sound", "icon", "level", "url", "isArchive"} {
		value := params[key]
		if value == nil || value == "" {
			continue
		}
		body[key] = value
	}
	raw, err := s.postJSON(ctx, endpoint, body, nil)
	if err != nil {
		return err
	}
	if code, ok := numberField(raw, "code"); !ok || code != 200 {
		message := stringField(raw, "message")
		if message == "" {
			message = "Bark delivery failed"
		}
		return &Error{Key: message}
	}
	return nil
}

// sendPushPlus is notifyService method 7.
func (s *Service) sendPushPlus(ctx context.Context, params map[string]any, title, content string) error {
	body, err := pushPlusData(params, title, content)
	if err != nil {
		return err
	}
	raw, err := s.postJSON(ctx, pushPlusURL, body, nil)
	if err != nil {
		return err
	}
	if code, ok := numberField(raw, "code"); !ok || code != 200 {
		message := stringField(raw, "msg")
		if message == "" {
			message = "pushPlus delivery failed"
		}
		return &Error{Key: message}
	}
	return nil
}

// sendPushDeer is notifyService method 8: form encoded, not JSON.
func (s *Service) sendPushDeer(ctx context.Context, params map[string]any, title, content string) error {
	endpoint, err := pushDeerURL(params)
	if err != nil {
		return err
	}
	pushKey, err := requiredText(params, "pushkey", "PushDeer PushKey")
	if err != nil {
		return err
	}
	form := url.Values{}
	form.Set("pushkey", pushKey)
	form.Set("text", title)
	form.Set("desp", content)
	form.Set("type", "markdown")
	raw, err := s.postJSON(ctx, endpoint, form.Encode(), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	})
	if err != nil {
		return err
	}
	if code, ok := numberField(raw, "code"); !ok || code != 0 {
		message := stringField(raw, "error")
		if message == "" {
			message = stringField(raw, "msg")
		}
		if message == "" {
			message = "PushDeer delivery failed"
		}
		return &Error{Key: message}
	}
	details, _ := raw["content"].(map[string]any)
	targets, _ := details["result"].([]any)
	if len(targets) == 0 {
		return fail("PushDeer delivery failed")
	}
	return nil
}

// --- shared request plumbing ------------------------------------------------

func (s *Service) deliver(ctx context.Context, method, endpoint, contentType, body string, header http.Header) error {
	request, err := http.NewRequestWithContext(ctx, method, endpoint, strings.NewReader(body))
	if err != nil {
		return &Error{Key: err.Error()}
	}
	for key, values := range header {
		for _, value := range values {
			request.Header.Add(key, value)
		}
	}
	if contentType != "" && request.Header.Get("Content-Type") == "" {
		request.Header.Set("Content-Type", contentType)
	}
	response, err := s.client.Do(request)
	if err != nil {
		return &Error{Key: err.Error()}
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if !isSuccess(response.StatusCode) {
		return &Error{Key: fmt.Sprintf("HTTP %d: %s", response.StatusCode, string(raw))}
	}
	return nil
}

// postJSON sends a JSON body and returns the decoded response object.
func (s *Service) postJSON(ctx context.Context, endpoint string, body any, header map[string]string) (map[string]any, error) {
	var encoded []byte
	switch typed := body.(type) {
	case string:
		encoded = []byte(typed)
	default:
		var err error
		encoded, err = json.Marshal(typed)
		if err != nil {
			return nil, err
		}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return nil, &Error{Key: err.Error()}
	}
	if len(header) == 0 {
		request.Header.Set("Content-Type", "application/json")
	}
	for key, value := range header {
		request.Header.Set(key, value)
	}
	return s.roundTrip(request)
}

// getJSON fetches a JSON object.
func (s *Service) getJSON(ctx context.Context, endpoint string) (map[string]any, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, &Error{Key: err.Error()}
	}
	return s.roundTrip(request)
}

func (s *Service) roundTrip(request *http.Request) (map[string]any, error) {
	response, err := s.client.Do(request)
	if err != nil {
		return nil, &Error{Key: err.Error()}
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if !isSuccess(response.StatusCode) {
		return nil, &Error{Key: fmt.Sprintf("HTTP %d: %s", response.StatusCode, string(raw))}
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return map[string]any{}, nil
	}
	if decoded == nil {
		decoded = map[string]any{}
	}
	return decoded, nil
}

// --- provider settings validation ------------------------------------------

// validateCustom is custom.validate: the request template must be safe to send.
func validateCustom(params map[string]any) error {
	if _, err := httpURL(params["url"]); err != nil {
		return err
	}
	if !contains(customMethods, strings.TrimSpace(text(params["method"]))) {
		return fail("Unsupported HTTP method")
	}
	contentType := strings.TrimSpace(text(params["contentType"]))
	if !contains(customContentType, contentType) {
		return fail("Unsupported content type")
	}
	headers, err := fields(params["headers"], false)
	if err != nil {
		return err
	}
	for key, value := range headers {
		text, isText := value.(string)
		if !isText || strings.ContainsAny(key+text, "\r\n") {
			return fail("Invalid request headers")
		}
	}
	body, isText := stringOrEmpty(params["body"])
	if !isText {
		return fail("Request body must be text")
	}
	if contentType != "text/plain" {
		if _, err := fields(body, true); err != nil {
			return err
		}
	}
	return nil
}

// barkURL is custom.barkUrl: a device key or a full URL.
func barkURL(params map[string]any) (string, error) {
	push := strings.TrimSpace(text(params["push"]))
	if push == "" {
		return "", fail("Bark device key or URL is required")
	}
	if strings.HasPrefix(push, "http://") || strings.HasPrefix(push, "https://") {
		return httpURL(push)
	}
	return "https://api.day.app/" + quote(push), nil
}

// pushPlusData validates and shapes the pushPlus body.
func pushPlusData(params map[string]any, title, content string) (map[string]any, error) {
	token, err := requiredText(params, "token", "pushPlus Token")
	if err != nil {
		return nil, err
	}
	template := text(params["template"])
	if template == "" {
		template = "html"
	}
	channel := text(params["channel"])
	if channel == "" {
		channel = "wechat"
	}
	data := map[string]any{
		"token":    token,
		"title":    title,
		"content":  content,
		"template": template,
		"channel":  channel,
	}
	if !contains(pushPlusTemplates, template) {
		return nil, fail("Unsupported pushPlus template")
	}
	if !contains(pushPlusChannels, channel) {
		return nil, fail("Unsupported pushPlus channel")
	}
	for _, key := range []string{"topic", "webhook", "callbackUrl", "to"} {
		value := params[key]
		if value == nil || value == "" {
			continue
		}
		text, isText := value.(string)
		if !isText {
			return nil, fail("pushPlus " + key + " must be text")
		}
		if trimmed := strings.TrimSpace(text); trimmed != "" {
			data[key] = trimmed
		}
	}
	if callback, ok := data["callbackUrl"].(string); ok && callback != "" {
		if _, err := httpURL(callback); err != nil {
			return nil, err
		}
	}
	return data, nil
}

// pushDeerURL validates the PushKey and resolves the endpoint.
func pushDeerURL(params map[string]any) (string, error) {
	if _, err := requiredText(params, "pushkey", "PushDeer PushKey"); err != nil {
		return "", err
	}
	raw := text(params["url"])
	if raw == "" {
		return defaultPushDeerURL, nil
	}
	return httpURL(strings.TrimSpace(raw))
}

// --- small helpers ---------------------------------------------------------

func requiredText(params map[string]any, key, label string) (string, error) {
	value, isText := params[key].(string)
	if !isText || strings.TrimSpace(value) == "" {
		return "", fail(label + " is required")
	}
	return strings.TrimSpace(value), nil
}

// httpURL refuses anything that is not an http(s) URL with a host.
func httpURL(value any) (string, error) {
	text, isText := value.(string)
	if !isText {
		return "", fail("An HTTP(S) URL is required")
	}
	parsed, err := url.Parse(text)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return "", fail("An HTTP(S) URL is required")
	}
	return text, nil
}

// fields is custom.fields: an object, a JSON object, or "key: value" lines.
func fields(value any, parseValues bool) (map[string]any, error) {
	if value == nil {
		return map[string]any{}, nil
	}
	switch typed := value.(type) {
	case map[string]any:
		return typed, nil
	case string:
		if strings.TrimSpace(typed) == "" {
			return map[string]any{}, nil
		}
		if strings.HasPrefix(strings.TrimLeft(typed, " \t\r\n"), "{") {
			var object map[string]any
			if err := json.Unmarshal([]byte(typed), &object); err != nil {
				return nil, &Error{Key: err.Error()}
			}
			if object == nil {
				return nil, fail("Expected a JSON object")
			}
			return object, nil
		}
		result := map[string]any{}
		for _, line := range lineBreakPattern.Split(typed, -1) {
			if strings.TrimSpace(line) == "" {
				continue
			}
			key, rest, found := strings.Cut(line, ":")
			if !found || strings.TrimSpace(key) == "" {
				return nil, fail("Expected key: value lines")
			}
			raw := strings.TrimSpace(rest)
			var item any = raw
			if parseValues {
				var decoded any
				if err := json.Unmarshal([]byte(raw), &decoded); err == nil {
					item = decoded
				}
			}
			result[strings.TrimSpace(key)] = item
		}
		return result, nil
	}
	return nil, fail("Expected an object or key: value lines")
}

// render substitutes $title / $content inside strings, objects and lists.
func render(value any, title, content string) any {
	switch typed := value.(type) {
	case string:
		return tokenPattern.ReplaceAllStringFunc(typed, func(match string) string {
			if match == "$title" {
				return title
			}
			return content
		})
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			out[key] = render(item, title, content)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for index, item := range typed {
			out[index] = render(item, title, content)
		}
		return out
	}
	return value
}

// quote is Python's quote(value, safe=''): every byte outside [A-Za-z0-9_.-~]
// percent-encoded, with a space written as %20 rather than "+".
func quote(value string) string {
	return strings.ReplaceAll(url.QueryEscape(value), "+", "%20")
}

// encodeForm is urlencode(values, doseq=True).
func encodeForm(values map[string]any) string {
	form := url.Values{}
	for key, value := range values {
		switch typed := value.(type) {
		case []any:
			for _, item := range typed {
				form.Add(key, sprint(item))
			}
		default:
			form.Add(key, sprint(typed))
		}
	}
	return form.Encode()
}

func sprint(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case float64:
		return strings.TrimSuffix(strings.TrimSuffix(fmt.Sprintf("%v", typed), "0"), ".")
	}
	return fmt.Sprintf("%v", value)
}

func titleName(params map[string]any) string {
	name := text(params["titleName"])
	if name == "" {
		return "title"
	}
	return name
}

func contentName(params map[string]any) string {
	name := text(params["contentName"])
	if name == "" {
		return "content"
	}
	return name
}

func sortedKeys(values map[string]any) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func stringOrEmpty(value any) (string, bool) {
	if value == nil {
		return "", true
	}
	text, ok := value.(string)
	return text, ok
}

func stringField(payload map[string]any, key string) string {
	value, _ := payload[key].(string)
	return value
}

func numberField(payload map[string]any, key string) (float64, bool) {
	switch typed := payload[key].(type) {
	case float64:
		return typed, true
	case int64:
		return float64(typed), true
	case int:
		return float64(typed), true
	case json.Number:
		parsed, err := typed.Float64()
		return parsed, err == nil
	}
	return 0, false
}
