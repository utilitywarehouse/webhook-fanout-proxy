package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestWebHookHandler_ServeHTTP_resp(t *testing.T) {
	webhookSecretKey := "test-signature-sec-key"
	os.Setenv("WH_FO_TEST2_SEC", webhookSecretKey)

	wg := sync.WaitGroup{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error": "not found"}`, http.StatusNotFound)
	}))
	defer server.Close()

	webhooks, err := webhookHandlers(t.Context(), "test_config.yaml", &wg)
	if err != nil {
		t.Fatal(err)
	}

	type req struct {
		method      string
		path        string
		headerKey   string
		headerValue string
		body        string
	}

	t.Run("webhook-test1", func(t *testing.T) {
		tests := []struct {
			name      string
			req       req
			respSatus int
			exptBody  string
		}{
			{
				"valid",
				req{"POST", "/webhook/test1", "", "", `{"something":"some"}`},
				200, "ok",
			},
			{
				"wrong-method",
				req{"GET", "/webhook/test1", "", "", "{}"},
				400, "",
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {

				event, err := http.NewRequest(tt.req.method, tt.req.path, strings.NewReader(tt.req.body))
				if err != nil {
					t.Fatal(err)
				}

				rr := httptest.NewRecorder()
				webhooks[0].ServeHTTP(rr, event)

				// Check the status code and body is what we expect.
				if status := rr.Code; status != tt.respSatus {
					t.Errorf("ServeHTTP() handler returned wrong status code: got %v want %v",
						status, tt.respSatus)
				}
				if rr.Body.String() != tt.exptBody {
					t.Errorf("ServeHTTP() handler returned unexpected body: got %v want %v",
						rr.Body.String(), tt.exptBody)
				}
			})
		}
	})

	t.Run("webhook-test2", func(t *testing.T) {
		tests := []struct {
			name      string
			req       req
			respSatus int
			exptBody  string
		}{
			{
				"wrong-method",
				req{"GET", "/test2", "", "", "{}"},
				400, "",
			},
			{
				"valid-tes2",
				req{"POST", "/test2", "X-Signature-SHA256", `sha256=` + computeHMAC(sha256.New, []byte("some_body"), webhookSecretKey), `some_body`},
				204, "",
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {

				event, err := http.NewRequest(tt.req.method, tt.req.path, strings.NewReader(tt.req.body))
				if err != nil {
					t.Fatal(err)
				}
				event.Header.Set(tt.req.headerKey, tt.req.headerValue)
				rr := httptest.NewRecorder()
				webhooks[1].ServeHTTP(rr, event)

				// Check the status code and body is what we expect.
				if status := rr.Code; status != tt.respSatus {
					t.Errorf("ServeHTTP() handler returned wrong status code: got %v want %v",
						status, tt.respSatus)
				}
				if rr.Body.String() != tt.exptBody {
					t.Errorf("ServeHTTP() handler returned unexpected body: got %v want %v",
						rr.Body.String(), tt.exptBody)
				}
			})
		}
	})

}

func TestWebHookHandler_ServeHTTP_proxy(t *testing.T) {
	wg := sync.WaitGroup{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error": "not found"}`, http.StatusNotFound)
	}))
	defer server.Close()

	webhooks, err := webhookHandlers(t.Context(), "test_config.yaml", &wg)
	if err != nil {
		t.Fatal(err)
	}

	type req struct {
		method string
		path   string
		body   string
	}

	matchRequest := func(r *http.Request, want req) {
		if r.Method != want.method {
			t.Errorf("proxy() method mismatch : got %v want %v", r.URL.Path, want.path)
		}
		body, _ := io.ReadAll(r.Body)

		if string(body) != want.body {
			t.Errorf("proxy() body mismatch : got %v want %v", r.URL.Path, want.path)
		}
	}

	t.Run("webhook-test1", func(t *testing.T) {
		var tReqCount1, tReqCount2 int
		tests := []struct {
			name string
			req  req
		}{
			{
				"valid",
				req{"POST", "/webhook/test1", `{"something":"some"}`},
			},
			{
				"valid-non-json",
				req{"POST", "/webhook/test1", `not-json`},
			},
		}
		for i, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {

				target1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					matchRequest(r, tt.req)
					tReqCount1 += 1
				}))
				defer target1.Close()

				target2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					matchRequest(r, tt.req)
					tReqCount2 += 1
				}))
				defer target2.Close()

				webhooks[0].Targets = append(webhooks[0].Targets, Target{URLs: []string{target1.URL, target2.URL}})

				event, err := http.NewRequest(tt.req.method, tt.req.path, strings.NewReader(tt.req.body))
				if err != nil {
					t.Fatal(err)
				}

				rr := httptest.NewRecorder()
				webhooks[0].ServeHTTP(rr, event)

				webhooks[0].wg.Wait()

				if tReqCount1 != i+1 {
					t.Errorf("target1 request counter mismatch : got %v want %v", tReqCount1, i+1)
				}
				if tReqCount2 != i+1 {
					t.Errorf("target1 request counter mismatch : got %v want %v", tReqCount1, i+1)
				}

			})
		}
	})
}

func TestWebHookHandler_ServeHTTP_eventFilter(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	server := func(name string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			hits[name]++
			mu.Unlock()
		}))
	}

	plain := server("plain")
	defer plain.Close()
	first := server("first")
	defer first.Close()
	second := server("second")
	defer second.Close()

	config := fmt.Sprintf(`webhooks:
  - path: /github
    method: POST
    targets:
      - urls: [%s]
      - urls: [%s, %s]
        events: [push, ping]
`, plain.URL, first.URL, second.URL)

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	wg := sync.WaitGroup{}
	webhooks, err := webhookHandlers(t.Context(), configPath, &wg)
	if err != nil {
		t.Fatal(err)
	}

	send := func(event string) {
		req := httptest.NewRequest(http.MethodPost, "/github", strings.NewReader(`{}`))
		req.Header.Set("X-GitHub-Event", event)
		webhooks[0].ServeHTTP(httptest.NewRecorder(), req)
		webhooks[0].wg.Wait()
	}

	send("pull_request")
	send("push")

	mu.Lock()
	defer mu.Unlock()
	want := map[string]int{"plain": 2, "first": 1, "second": 1}
	for name, count := range want {
		if hits[name] != count {
			t.Errorf("%s requests: got %d want %d", name, hits[name], count)
		}
	}
}

func TestTargetMatches(t *testing.T) {
	tests := []struct {
		name   string
		target Target
		event  string
		want   bool
	}{
		{"no filter matches anything", Target{URLs: []string{"x"}}, "pull_request", true},
		{"listed event", Target{URLs: []string{"x"}, Events: []string{"push", "ping"}}, "push", true},
		{"unlisted event", Target{URLs: []string{"x"}, Events: []string{"push", "ping"}}, "pull_request", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.target.matches(tt.event); got != tt.want {
				t.Errorf("matches(%q) = %v, want %v", tt.event, got, tt.want)
			}
		})
	}
}

func TestWebHookHandler_ServeHTTP_bodyTooLarge(t *testing.T) {
	wg := sync.WaitGroup{}

	webhooks, err := webhookHandlers(t.Context(), "test_config.yaml", &wg)
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/webhook/test1", strings.NewReader(strings.Repeat("a", maxBodyBytes+1)))
	rr := httptest.NewRecorder()

	webhooks[0].ServeHTTP(rr, req)

	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("ServeHTTP() handler returned wrong status code: got %v want %v", rr.Code, http.StatusRequestEntityTooLarge)
	}
}
