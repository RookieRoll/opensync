package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"opensync/internal/jobs"
	"opensync/internal/repository"
	"opensync/internal/settings"
)

type completionStore struct {
	Store
	providers []map[string]any
}

func (s completionStore) QueryRows(query string, args ...any) ([]map[string]any, error) {
	return s.providers, nil
}

func TestCompletedJobNotifiesEnabledFailureChannelInViewerLanguage(t *testing.T) {
	received := make(chan string, 1)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]string
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		received <- payload["subject"] + " " + payload["body"]
		w.WriteHeader(http.StatusNoContent)
	}))
	defer endpoint.Close()
	params, _ := json.Marshal(map[string]any{"url": endpoint.URL, "method": "POST", "contentType": "application/json", "needContent": true, "titleName": "subject", "contentName": "body"})
	service := New(completionStore{providers: []map[string]any{{"method": 0, "onlyFailed": 1, "params": string(params)}}}, endpoint.Client())
	job := repository.Job{SrcPath: "/one", DstPath: "/two"}
	for _, status := range []int64{repository.TaskStatusSuccess, repository.TaskStatusPartial} {
		err := service.TaskCompleted(context.Background(), settings.DefaultCatalogue(), "en", job, jobs.Outcome{Status: status}, map[string]int64{"allNum": 1}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if status == repository.TaskStatusSuccess && len(received) != 0 {
			t.Fatal("success sent to a failure-only channel")
		}
	}
	select {
	case msg := <-received:
		if !strings.Contains(msg, "partially failed") || !strings.Contains(msg, "/one") || !strings.Contains(msg, "/two") {
			t.Fatal(msg)
		}
	default:
		t.Fatal("failure notification missing")
	}
}
