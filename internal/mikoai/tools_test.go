package mikoai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

var approved = ToolPolicy{Approve: func(context.Context, string, string) bool { return true }}

func TestGetTools(t *testing.T) {
	tools := ToolPolicy{Web: mockWeb(t), Approve: approved.Approve}.tools()

	if len(tools) != 4 {
		t.Fatalf("expected 4 tools, got %d", len(tools))
	}

	names := make([]string, len(tools))
	for i, tool := range tools {
		names[i] = tool.Function.Name
	}
	expected := []string{"web_search", "web_fetch", "read_file", "run_command"}
	for i, name := range expected {
		if names[i] != name {
			t.Errorf("tool[%d].Function.Name = %q, want %q", i, names[i], name)
		}
	}

	for _, tool := range tools {
		params, ok := tool.Function.Parameters.(map[string]interface{})
		if !ok {
			t.Errorf("tool %q: Parameters not a map", tool.Function.Name)
			continue
		}
		if params["type"] != "object" {
			t.Errorf("tool %q: params.type = %v, want 'object'", tool.Function.Name, params["type"])
		}
		props, ok := params["properties"].(map[string]interface{})
		if !ok {
			t.Errorf("tool %q: params.properties not a map", tool.Function.Name)
			continue
		}
		requiredRaw := params["required"]
		if requiredRaw == nil {
			t.Errorf("tool %q: params.required is nil", tool.Function.Name)
			continue
		}
		var required []string
		switch v := requiredRaw.(type) {
		case []interface{}:
			for _, item := range v {
				s, _ := item.(string)
				required = append(required, s)
			}
		case []string:
			required = v
		default:
			t.Errorf("tool %q: params.required has unexpected type %T", tool.Function.Name, requiredRaw)
			continue
		}
		if len(required) != 1 {
			t.Errorf("tool %q: expected 1 required field, got %d", tool.Function.Name, len(required))
		}
		reqField := required[0]
		if _, ok := props[reqField]; !ok {
			t.Errorf("tool %q: required field %q missing from properties", tool.Function.Name, reqField)
		}
	}
}

func executeApproved(t *testing.T, name string, args json.RawMessage) (string, error) {
	t.Helper()
	call, err := (ToolCallFunction{Name: name, Arguments: args}).invocation()
	if err != nil {
		return "", err
	}
	return approved.execute(t.Context(), call)
}

func TestExecuteToolUnknown(t *testing.T) {
	_, err := executeApproved(t, "nonexistent", json.RawMessage(`{}`))
	if err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Errorf("expected 'unknown tool' error, got %v", err)
	}
}

func TestExecuteToolReadFileInvalidArgs(t *testing.T) {
	_, err := executeApproved(t, "read_file", json.RawMessage(`invalid`))
	if err == nil || !strings.Contains(err.Error(), "invalid arguments") {
		t.Errorf("expected 'invalid arguments' error, got %v", err)
	}
}

func TestExecuteToolReadFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.txt")
	if err := os.WriteFile(path, []byte("hello world"), 0644); err != nil {
		t.Fatal(err)
	}

	args, _ := json.Marshal(toolArgs{Path: path})
	result, err := executeApproved(t, "read_file", args)
	if err != nil {
		t.Fatal(err)
	}
	if result != "hello world" {
		t.Errorf("got %q, want %q", result, "hello world")
	}
}

func TestExecuteToolRunCommand(t *testing.T) {
	args, _ := json.Marshal(toolArgs{Command: "echo hello"})
	result, err := executeApproved(t, "run_command", args)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(result) != "hello" {
		t.Errorf("expected 'hello', got %q", result)
	}
}

func TestExecuteToolRunCommandInvalidArgs(t *testing.T) {
	_, err := executeApproved(t, "run_command", json.RawMessage(`not json`))
	if err == nil || !strings.Contains(err.Error(), "invalid arguments") {
		t.Errorf("expected 'invalid arguments' error, got %v", err)
	}
}

func TestReadFileContentEmptyPath(t *testing.T) {
	_, err := ReadFileContent("")
	if err == nil || !strings.Contains(err.Error(), "empty") {
		t.Errorf("expected 'empty' error, got %v", err)
	}
	_, err = ReadFileContent("   ")
	if err == nil || !strings.Contains(err.Error(), "empty") {
		t.Errorf("expected 'empty' error for whitespace path, got %v", err)
	}
}

func TestReadFileContentNotExist(t *testing.T) {
	_, err := ReadFileContent("/nonexistent/path/xyz123")
	if err == nil || !strings.Contains(err.Error(), "cannot access") {
		t.Errorf("expected 'cannot access' error, got %v", err)
	}
}

func TestReadFileContentIsDir(t *testing.T) {
	dir := t.TempDir()
	_, err := ReadFileContent(dir)
	if err == nil || !strings.Contains(err.Error(), "directory") {
		t.Errorf("expected 'directory' error, got %v", err)
	}
}

func TestReadFileContentSuccess(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hello.txt")
	content := "hello\nworld\n"
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	result, err := ReadFileContent(path)
	if err != nil {
		t.Fatal(err)
	}
	if result != content {
		t.Errorf("got %q, want %q", result, content)
	}
}

func TestReadFileContentBinary(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "binary.bin")
	if err := os.WriteFile(path, []byte{0, 1, 2}, 0644); err != nil {
		t.Fatal(err)
	}

	_, err := ReadFileContent(path)
	if err == nil || !strings.Contains(err.Error(), "binary") {
		t.Errorf("expected 'binary' error, got %v", err)
	}
}

func TestReadFileContentTooLarge(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "large.txt")
	data := make([]byte, maxFileSize+1)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}

	_, err := ReadFileContent(path)
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("expected 'too large' error, got %v", err)
	}
}

func TestRunCommandEmpty(t *testing.T) {
	_, err := runCommand(t.Context(), "")
	if err == nil || !strings.Contains(err.Error(), "empty") {
		t.Errorf("expected 'empty' error, got %v", err)
	}
	_, err = runCommand(t.Context(), "   ")
	if err == nil || !strings.Contains(err.Error(), "empty") {
		t.Errorf("expected 'empty' error, got %v", err)
	}
}

func TestRunCommandSuccess(t *testing.T) {
	result, err := runCommand(t.Context(), "echo hello world")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(result) != "hello world" {
		t.Errorf("got %q, want 'hello world'", result)
	}
}

func TestRunCommandExitError(t *testing.T) {
	result, err := runCommand(t.Context(), "false")
	if err == nil || !strings.Contains(err.Error(), "exit error") {
		t.Errorf("expected 'exit error', got %v", err)
	}
	if result != "" {
		t.Errorf("expected empty stdout, got %q", result)
	}
}

func TestRunCommandWithStderr(t *testing.T) {
	result, err := runCommand(t.Context(), "echo out && echo err >&2")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result, "out") {
		t.Errorf("expected stdout 'out' in result, got %q", result)
	}
	if !strings.Contains(result, "err") {
		t.Errorf("expected stderr 'err' in result, got %q", result)
	}
}

func TestBoundedCommand(t *testing.T) {
	out, err := runCommand(t.Context(), "head -c 100000 /dev/zero")
	if err != nil || len(out) > cmdMaxOutput+30 || !strings.Contains(out, "truncated") {
		t.Fatal(len(out), err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := runCommand(ctx, "echo hello"); err != context.Canceled {
		t.Error(err)
	}
	if _, err := ReadFileContent("/dev/null"); err == nil {
		t.Fatal("accepted special file")
	}
}

func TestMixedToolBatchBlocked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "note")
	if err := os.WriteFile(path, []byte("note"), 0600); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(toolArgs{Path: path})
	local := ToolCall{Function: ToolCallFunction{Name: "read_file", Arguments: args}}
	search := ToolCall{Function: ToolCallFunction{Name: "web_search", Arguments: json.RawMessage(`{"query":"example"}`)}}
	fetch := ToolCall{Function: ToolCallFunction{Name: "web_fetch", Arguments: json.RawMessage(`{"url":"https://example.com/"}`)}}
	for _, calls := range [][]ToolCall{{local, search}, {local, fetch}, {search, local}, {fetch, local}} {
		p := ToolPolicy{Web: mockWeb(t), Approve: approved.Approve}
		session := toolSession{policy: p, remaining: maxToolCalls}
		req := ollamaRequest{Tools: p.tools()}
		err := session.apply(t.Context(), &req, Message{ToolCalls: calls})
		if err == nil || session.remaining != maxToolCalls-1 || len(req.Messages) != 2 {
			t.Errorf("expected only first call in %s then %s to succeed, got %v", calls[0].Function.Name, calls[1].Function.Name, err)
		}
	}
}

func TestToolBatchBudget(t *testing.T) {
	dir := t.TempDir()
	calls := make([]ToolCall, 16)
	for i := range calls {
		path := filepath.Join(dir, strconv.Itoa(i))
		if err := os.WriteFile(path, []byte("ok"), 0600); err != nil {
			t.Fatal(err)
		}
		args, _ := json.Marshal(toolArgs{Path: path})
		calls[i].Function = ToolCallFunction{Name: "read_file", Arguments: args}
	}
	approvals := 0
	p := ToolPolicy{Approve: func(context.Context, string, string) bool { approvals++; return true }}
	session := toolSession{policy: p, remaining: maxToolCalls}
	req := ollamaRequest{Tools: p.tools()}
	apply := func(calls []ToolCall) error { return session.apply(t.Context(), &req, Message{ToolCalls: calls}) }
	if err := apply(calls[:8]); err != nil {
		t.Fatal(err)
	}
	if err := apply(calls[7:]); err == nil || approvals != 8 {
		t.Fatalf("oversized batch: %v, approvals %d", err, approvals)
	}
	if err := apply(calls[8:]); err != nil {
		t.Fatal(err)
	}
	if approvals != 16 || len(req.Tools) != 0 || session.remaining != 0 {
		t.Fatalf("approvals %d, tools %d, remaining %d", approvals, len(req.Tools), session.remaining)
	}
	if err := apply(calls[:1]); err == nil || approvals != 16 {
		t.Fatal("accepted a seventeenth call")
	}
}

func TestRepeatedFetchWithinBatch(t *testing.T) {
	p := ToolPolicy{Web: mockWeb(t)}
	calls := []ToolCall{}
	for _, id := range []string{"a", "b", "c"} {
		args, _ := json.Marshal(toolArgs{URL: "https://example.com/#" + id, Query: id})
		calls = append(calls, ToolCall{ID: id, Function: ToolCallFunction{Name: "web_fetch", Arguments: args}})
	}
	for range 2 {
		session := toolSession{policy: p, remaining: maxToolCalls}
		req := ollamaRequest{Tools: p.tools()}
		if err := session.apply(t.Context(), &req, Message{ToolCalls: calls}); err != nil {
			t.Fatal(err)
		}
		if len(req.Tools) != 0 || len(req.Messages) != 4 {
			t.Fatal("expected three results and no further tools")
		}
		for i, result := range req.Messages[1:] {
			if result.ToolCallID != calls[i].ID || strings.Contains(result.Content, "skipped") != (i == 2) {
				t.Fatal(result)
			}
		}
	}
}

func TestWebTimeoutAllowsAnswerFromSearchResults(t *testing.T) {
	p := ToolPolicy{Web: mockWeb(t), Approve: approved.Approve}
	search := ToolCall{Function: ToolCallFunction{Name: "web_search", Arguments: json.RawMessage(`{"query":"example"}`)}}
	fetch := ToolCall{ID: "page", Function: ToolCallFunction{Name: "web_fetch", Arguments: json.RawMessage(`{"url":"https://example.com/"}`)}}
	session := toolSession{policy: p, remaining: maxToolCalls}
	req := ollamaRequest{Tools: p.tools()}
	if err := session.apply(t.Context(), &req, Message{ToolCalls: []ToolCall{search}}); err != nil {
		t.Fatal(err)
	}
	p.Web.client.Transport = transport(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("timeout with private request details")
	})
	if err := session.apply(t.Context(), &req, Message{ToolCalls: []ToolCall{fetch}}); err != nil {
		t.Fatal(err)
	}
	result := req.Messages[3]
	if !strings.Contains(req.Messages[1].Content, "Result One") || result.ToolCallID != "page" ||
		!strings.Contains(result.Content, "TinyFish request failed or timed out") || strings.Contains(result.Content, "private request details") {
		t.Fatal(req.Messages)
	}
	if session.remaining != maxToolCalls-2 || session.policy.Approve != nil {
		t.Fatal("web failure changed the call budget or local permissions")
	}
}
