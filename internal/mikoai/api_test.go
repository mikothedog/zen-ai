package mikoai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func mockOllama(t *testing.T, h http.HandlerFunc) *API {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &API{client: ollamaClient{baseURL: srv.URL}}
}

func mockChat(t *testing.T, h http.HandlerFunc) *API {
	t.Helper()
	return mockOllama(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			fmt.Fprintln(w, `{"models":[{"name":"local"},{"name":"test-model"}]}`)
		case "/api/show":
			fmt.Fprintln(w, `{"capabilities":["completion","tools"]}`)
		case "/api/chat":
			h(w, r)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
}

func chatRequest(query string) *http.Request {
	return modelChatRequest("local", query)
}

func modelChatRequest(model, query string) *http.Request {
	body, _ := json.Marshal(ChatRequest{Model: model, Messages: []Message{{Role: "user", Content: query}}})
	r := httptest.NewRequest("POST", "/api/chat", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	return r
}

func TestAPIAndShutdown(t *testing.T) {
	unloaded := make(chan string, 1)
	api := mockOllama(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/show":
			fmt.Fprintln(w, `{"capabilities":["completion"]}`)
		case "/api/tags":
			fmt.Fprint(w, `{"models":[{"name":"local"},{"name":"other:cloud"}]}`)
		case "/api/chat":
			var req ollamaRequest
			json.NewDecoder(r.Body).Decode(&req)
			if len(req.Tools) > 0 {
				t.Error("tools should be disabled")
			}
			fmt.Fprintln(w, `{"message":{"content":"ok"},"done":true}`)
		case "/api/generate":
			var req ollamaUnloadRequest
			json.NewDecoder(r.Body).Decode(&req)
			unloaded <- req.Model
		default:
			t.Error(r.URL.Path)
		}
	})
	rec := httptest.NewRecorder()
	api.HandleModels(rec, httptest.NewRequest("GET", "/api/models", nil))
	if strings.TrimSpace(rec.Body.String()) != `[{"name":"local"}]` {
		t.Fatal(rec.Body.String())
	}
	rec = httptest.NewRecorder()
	api.HandleChat(rec, chatRequest("hello"))
	if !strings.Contains(rec.Body.String(), `"content":"ok"`) {
		t.Fatal(rec.Body.String())
	}
	api.Shutdown(&http.Server{})
	select {
	case name := <-unloaded:
		if name != "local" {
			t.Error(name)
		}
	default:
		t.Fatal("did not unload")
	}
}

func TestBusyAndCancellation(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	api := mockChat(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		close(started)
		select {
		case <-r.Context().Done():
			close(stopped)
		case <-time.After(3 * time.Second):
			t.Error("upstream still running")
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		api.HandleChat(httptest.NewRecorder(), chatRequest("hello").WithContext(ctx))
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("no request")
	}
	rec := httptest.NewRecorder()
	api.HandleChat(rec, chatRequest("another"))
	if rec.Code != 409 {
		t.Error(rec.Code)
	}
	cancel()
	<-done
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("cancellation did not propagate")
	}
}

func TestChatFailures(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		body, want string
	}{
		{"invalid", 200, "invalid", "incomplete"},
		{"truncated", 200, `{"message":{"content":"part"}}`, "incomplete"},
		{"empty", 200, `{"done":true}`, "empty"},
		{"error", 200, `{"error":"backend failure"}`, "backend failure"},
		{"unsupported request", 400, "bad model", "400"},
		{"server error", 500, "busy", "500"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			api := mockChat(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			rec := httptest.NewRecorder()
			api.Policy = approved
			api.HandleChat(rec, chatRequest("hi"))
			if calls != 1 || !strings.Contains(rec.Body.String(), `"error":`) || !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatal(calls, rec.Body.String())
			}
		})
	}
}

func TestToolLimits(t *testing.T) {
	api := mockChat(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, `{"message":{"tool_calls":[{"function":{"name":"read_file","arguments":{"path":"/dev/null"}}}]},"done":true}`)
	})
	calls := 0
	policy := ToolPolicy{Approve: func(context.Context, string, string) bool { calls++; return false }}
	rec := httptest.NewRecorder()
	api.stream(t.Context(), rec, ChatRequest{Model: "local"}, policy)
	if calls != 1 || !strings.Contains(rec.Body.String(), "declined") {
		t.Error(rec.Body.String())
	}
	rec = httptest.NewRecorder()
	api.stream(t.Context(), rec, ChatRequest{Model: "local"}, ToolPolicy{})
	if !strings.Contains(rec.Body.String(), "unexpected tool") {
		t.Error(rec.Body.String())
	}
}

func TestRepeatedToolCallEndsLoop(t *testing.T) {
	rounds := 0
	api := mockChat(t, func(w http.ResponseWriter, r *http.Request) {
		rounds++
		if rounds > 3 {
			var req ollamaRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
				return
			}
			if len(req.Tools) != 0 || !strings.Contains(req.Messages[len(req.Messages)-1].Content, "skipped") {
				t.Error("expected plain summary after repeated call")
			}
			fmt.Fprintln(w, `{"message":{"content":"summary"},"done":true}`)
			return
		}
		fmt.Fprintln(w, `{"message":{"tool_calls":[{"function":{"name":"run_command","arguments":{"command":"echo ok"}}}]},"done":true}`)
	})
	calls := 0
	policy := ToolPolicy{Approve: func(context.Context, string, string) bool { calls++; return true }}
	rec := httptest.NewRecorder()
	api.stream(t.Context(), rec, ChatRequest{Model: "local"}, policy)
	if calls != 2 || rounds != 4 || !strings.Contains(rec.Body.String(), "summary") {
		t.Error(calls, rec.Body.String())
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func BenchmarkReadTurn(b *testing.B) {
	body := strings.Repeat(`{"message":{"content":"word "}}`+"\n", 500) + `{"done":true}`
	b.ReportAllocs()
	for b.Loop() {
		total := 0
		_, err := readTurn(strings.NewReader(body), &total, func(chatChunk) error { return nil })
		if err != nil {
			b.Fatal(err)
		}
	}
}

func TestAutomaticSearchAndFetchRoundTrip(t *testing.T) {
	api := mockChat(t, func(w http.ResponseWriter, r *http.Request) {
		var req ollamaRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if len(req.Tools) != 2 || req.Tools[1].Function.Name != "web_fetch" || req.Tools[0].Type != "function" || req.Tools[0].Function.Name != "web_search" {
			t.Error("expected both web tools")
		}
		if len(req.Messages) == 1 {
			fmt.Fprintln(w, `{"message":{"tool_calls":[{"id":"first","function":{"name":"web_search","arguments":{"query":"example"}}}]},"done":true}`)
			return
		}
		result := req.Messages[len(req.Messages)-1]
		if len(req.Messages) == 3 {
			if result.Role != "tool" || result.ToolName != "web_search" || result.ToolCallID != "first" || !strings.Contains(result.Content, "Result One") {
				t.Error("missing search results")
			}
			fmt.Fprintln(w, `{"message":{"tool_calls":[{"id":"second","function":{"name":"web_fetch","arguments":{"url":"https://example.com/"}}}]},"done":true}`)
			return
		}
		if result.Role != "tool" || result.ToolName != "web_fetch" || result.ToolCallID != "second" || !strings.Contains(result.Content, "Page contents") {
			t.Error("missing fetched page")
		}
		fmt.Fprintln(w, `{"message":{"content":"answer"},"done":true}`)
	})
	api.Policy.Web = mockWeb(t)
	rec := httptest.NewRecorder()
	api.HandleChat(rec, chatRequest("question"))
	if !strings.Contains(rec.Body.String(), `"content":"answer"`) {
		t.Error(rec.Body.String())
	}
}

func TestBadInputAndModelErrors(t *testing.T) {
	api := mockOllama(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "offline", 503) })
	for _, payload := range []string{
		`{"model":"x","messages":[{"role":"user","content":"hi"}]} {}`,
		`{"model":"x","messages":[{"role":"user","content":"hi","tool_calls":[{}]}]}`,
		`{"model":"x","messages":[{"role":"tool","content":"data"},{"role":"user","content":"hi"}]}`,
		"bad", `{}`, `{"model":"x:cloud","messages":[{"role":"user"}]}`, `{"model":"x","messages":[{"role":"assistant"}]}`} {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/api/chat", strings.NewReader(payload))
		r.Header.Set("Content-Type", "application/json")
		api.HandleChat(rec, r)
		if rec.Code != 400 {
			t.Error(rec.Code)
		}
	}

	rec := httptest.NewRecorder()
	api.HandleModels(rec, httptest.NewRequest("GET", "/api/models", nil))
	if rec.Code != 502 {
		t.Error(rec.Code)
	}
}

func TestCapabilitySelection(t *testing.T) {
	var probes int
	api := mockOllama(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			fmt.Fprintln(w, `{"models":[{"name":"tools"},{"name":"plain"},{"name":"unknown"}]}`)
			return
		}
		var req ollamaRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if r.URL.Path == "/api/show" {
			probes++
			switch req.Model {
			case "tools":
				fmt.Fprintln(w, `{"capabilities":["completion","tools"]}`)
			case "plain":
				fmt.Fprintln(w, `{"capabilities":["completion"]}`)
			default:
				http.Error(w, "unavailable", 503)
			}
			return
		}
		want := 0
		if req.Model == "tools" {
			want = 4
		}
		if len(req.Tools) != want {
			t.Errorf("%s: got %d tools, want %d", req.Model, len(req.Tools), want)
		}
		if req.Messages[0].Content != "!unchanged" {
			t.Error("unexpected manual search")
		}
		fmt.Fprintln(w, `{"message":{"content":"ok"},"done":true}`)
	})
	api.Policy = ToolPolicy{Web: mockWeb(t), Approve: approved.Approve}
	for _, model := range []string{"tools", "tools", "plain", "plain", "unknown", "unknown"} {
		r := modelChatRequest(model, "!unchanged")
		rec := httptest.NewRecorder()
		api.HandleChat(rec, r)
		if model == "unknown" {
			if rec.Code != 502 {
				t.Error(rec.Code)
			}
			continue
		}
		if !strings.Contains(rec.Body.String(), `"content":"ok"`) {
			t.Fatal(rec.Body.String())
		}
	}
	if probes != 6 {
		t.Errorf("expected 6 probes, got %d", probes)
	}
}

func TestWebCannotInvokeLocalTools(t *testing.T) {
	calls := 0
	api := mockChat(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			fmt.Fprintln(w, `{"message":{"tool_calls":[{"function":{"name":"web_fetch","arguments":{"url":"https://example.com/"}}}]},"done":true}`)
			return
		}
		var req ollamaRequest
		json.NewDecoder(r.Body).Decode(&req)
		if len(req.Tools) != 2 || req.Tools[0].Function.Name != "web_search" || req.Tools[1].Function.Name != "web_fetch" {
			t.Error("local tools should not be offered after fetch")
		}
		fmt.Fprintln(w, `{"message":{"tool_calls":[{"function":{"name":"run_command","arguments":{"command":"echo nope"}}}]},"done":true}`)
	})
	p := ToolPolicy{Web: mockWeb(t), Approve: func(context.Context, string, string) bool { t.Error("unexpected local request"); return false }}
	rec := httptest.NewRecorder()
	api.stream(t.Context(), rec, ChatRequest{Model: "local"}, p)
	if !strings.Contains(rec.Body.String(), "tool disabled") {
		t.Error(rec.Body.String())
	}
}
