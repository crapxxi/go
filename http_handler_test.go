package gosis1

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type gateParser struct {
	DefaultURLParser
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
}

func (p *gateParser) Parse(input URLInput) (*ParsedPathResult, error) {
	if p.calls.Add(1) == 2 {
		close(p.started)
		<-p.release
	}
	return p.DefaultURLParser.Parse(input)
}

func newTestServer(t *testing.T, parser URLParser, workers, queueSize int) (*httptest.Server, *WorkerPool) {
	t.Helper()
	service := NewTaskService(parser)
	pool, err := NewWorkerPool(service, workers, queueSize)
	if err != nil {
		t.Fatalf("NewWorkerPool: %v", err)
	}
	ts := httptest.NewServer(NewServer(service, pool).Handler())
	t.Cleanup(func() {
		ts.Close()
		pool.Shutdown()
	})
	return ts, pool
}

func postTask(t *testing.T, ts *httptest.Server, body string) *http.Response {
	t.Helper()
	resp, err := http.Post(ts.URL+"/tasks", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST /tasks: %v", err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func decodeCreated(t *testing.T, resp *http.Response) createTaskResponse {
	t.Helper()
	var out createTaskResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out
}

func TestCreateTaskAccepted(t *testing.T) {
	ts, _ := newTestServer(t, &DefaultURLParser{}, 2, 10)

	resp := postTask(t, ts, `{"url":"https://example.com/api/users"}`)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", resp.StatusCode)
	}
	out := decodeCreated(t, resp)
	if out.ID == "" || out.Status != "queued" {
		t.Fatalf("unexpected body: %+v", out)
	}
}

func TestCreateTaskMalformedJSON(t *testing.T) {
	ts, _ := newTestServer(t, &DefaultURLParser{}, 2, 10)

	resp := postTask(t, ts, `{not json`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

func TestCreateTaskInvalidURL(t *testing.T) {
	ts, _ := newTestServer(t, &DefaultURLParser{}, 2, 10)

	resp := postTask(t, ts, `{"url":""}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

func TestGetTaskCompleted(t *testing.T) {
	ts, pool := newTestServer(t, &DefaultURLParser{}, 2, 10)

	id := decodeCreated(t, postTask(t, ts, `{"url":"https://example.com/api/users"}`)).ID
	pool.Shutdown()

	resp, err := http.Get(ts.URL + "/tasks/" + id)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	var out taskResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.ID != id || out.Status != StatusCompleted {
		t.Fatalf("unexpected task: %+v", out)
	}
	if out.Result == nil || out.Result.SegmentCount != 2 {
		t.Fatalf("unexpected result: %+v", out.Result)
	}
}

func TestGetTaskNotFound(t *testing.T) {
	ts, _ := newTestServer(t, &DefaultURLParser{}, 2, 10)

	resp, err := http.Get(ts.URL + "/tasks/task-999")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
}

func TestWrongMethod(t *testing.T) {
	ts, _ := newTestServer(t, &DefaultURLParser{}, 2, 10)

	resp, err := http.Get(ts.URL + "/tasks")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", resp.StatusCode)
	}
}

func TestCreateTaskQueueFull(t *testing.T) {
	parser := &gateParser{started: make(chan struct{}), release: make(chan struct{})}
	ts, _ := newTestServer(t, parser, 1, 1)

	postTask(t, ts, `{"url":"https://example.com/a"}`)
	<-parser.started
	if resp := postTask(t, ts, `{"url":"https://example.com/b"}`); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("second status = %d, want 202", resp.StatusCode)
	}
	resp := postTask(t, ts, `{"url":"https://example.com/c"}`)
	close(parser.release)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("third status = %d, want 503", resp.StatusCode)
	}
}

func TestCreateTaskAfterShutdown(t *testing.T) {
	ts, pool := newTestServer(t, &DefaultURLParser{}, 2, 10)
	pool.Shutdown()

	resp := postTask(t, ts, `{"url":"https://example.com/a"}`)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
}

func TestConcurrentRequests(t *testing.T) {
	const n = 20
	ts, pool := newTestServer(t, &DefaultURLParser{}, 4, n)

	ids := make([]string, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			body := fmt.Sprintf(`{"url":"https://example.com/item/%d"}`, i)
			resp := postTask(t, ts, body)
			if resp.StatusCode != http.StatusAccepted {
				t.Errorf("status = %d, want 202", resp.StatusCode)
				return
			}
			ids[i] = decodeCreated(t, resp).ID
		}()
	}
	wg.Wait()

	pool.Shutdown()

	seen := make(map[string]bool)
	for _, id := range ids {
		if id == "" || seen[id] {
			t.Fatalf("empty or duplicate id: %q", id)
		}
		seen[id] = true

		resp, err := http.Get(ts.URL + "/tasks/" + id)
		if err != nil {
			t.Fatalf("GET: %v", err)
		}
		var out taskResponse
		json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		if out.Status != StatusCompleted {
			t.Fatalf("task %s status = %s, want COMPLETED", id, out.Status)
		}
	}
}
