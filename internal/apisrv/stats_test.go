package apisrv

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestStatsEndpointValidation(t *testing.T) {
	fake := newFakeAliyun(t)
	config := testConfig(t, fake)
	_, httpServer := newTestServer(t, config)
	client := httpServer.Client()
	target := httpServer.URL + "/v1/stats"
	jsonHeaders := map[string]string{"Content-Type": "application/json"}

	if query := do(t, client, http.MethodGet, target+"?page=1", "", nil); query.StatusCode != http.StatusBadRequest {
		t.Fatalf("query string = %d", query.StatusCode)
	}
	if wrongType := do(t, client, http.MethodPost, target, `{"files":1,"bytes":2}`, map[string]string{"Content-Type": "text/plain"}); wrongType.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("content type = %d", wrongType.StatusCode)
	}

	invalidBodies := []string{
		`{}`,
		`[]`,
		`{"files":true,"bytes":0}`,
		`{"files":-1,"bytes":0}`,
		`{"files":1,"bytes":"1"}`,
		`{"files":1,"bytes":1,"name":"extra"}`,
		`{"files":0,"bytes":5}`,
		`{"files":1,"bytes":9223372036854775808}`,
		`{"files":1.5,"bytes":2}`,
		"",
	}
	for _, body := range invalidBodies {
		if rejected := do(t, client, http.MethodPost, target, body, jsonHeaders); rejected.StatusCode != http.StatusBadRequest {
			t.Fatalf("invalid report %q = %d", body, rejected.StatusCode)
		}
	}
	if totals := readBody(t, do(t, client, http.MethodGet, target, "", nil)); !strings.Contains(totals, `"files":"0"`) {
		t.Fatalf("invalid reports moved the totals: %s", totals)
	}

	if accepted := do(t, client, http.MethodPost, target, `{"files":3,"bytes":1234567890123}`, jsonHeaders); accepted.StatusCode != http.StatusNoContent {
		t.Fatalf("valid report = %d", accepted.StatusCode)
	}
	totals := map[string]string{}
	if err := json.Unmarshal([]byte(readBody(t, do(t, client, http.MethodGet, target, "", nil))), &totals); err != nil {
		t.Fatal(err)
	}
	if totals["files"] != "3" || totals["bytes"] != "1234567890123" {
		t.Fatalf("totals = %v", totals)
	}

	oversized := `{"files":1,"bytes":1,"pad":"` + strings.Repeat("x", 300) + `"}`
	if rejected := do(t, client, http.MethodPost, target, oversized, jsonHeaders); rejected.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized report = %d", rejected.StatusCode)
	}
	if totals := readBody(t, do(t, client, http.MethodGet, target, "", nil)); !strings.Contains(totals, `"files":"3"`) {
		t.Fatalf("oversized report moved the totals: %s", totals)
	}
}
