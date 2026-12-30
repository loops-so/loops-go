package loops

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// attempt describes how the mock API handles one request. Like the real API,
// it claims the idempotency key before processing and answers 409 to a key it
// has already claimed.
type attempt struct {
	rejectWith int  // answer with this status before claiming the key
	drop       bool // close the connection before claiming the key
	hang       bool // process, then never answer
	status     int  // answer after processing, 200 when zero
}

func TestSend_Retries(t *testing.T) {
	origSleep := sleep
	sleep = func(context.Context, time.Duration) error { return nil }
	defer func() { sleep = origSleep }()

	tests := []struct {
		name            string
		attempts        []attempt
		wantAttempts    int
		wantProcessed   int
		wantUnconfirmed bool
		wantStatus      int
	}{
		{name: "429, then accepted", attempts: []attempt{{rejectWith: 429}, {}}, wantAttempts: 2, wantProcessed: 1},
		{name: "500 before processing, then accepted", attempts: []attempt{{rejectWith: 500}, {}}, wantAttempts: 2, wantProcessed: 1},
		{name: "dropped, then accepted", attempts: []attempt{{drop: true}, {}}, wantAttempts: 2, wantProcessed: 1},
		{name: "429 every time", attempts: []attempt{{rejectWith: 429}, {rejectWith: 429}, {rejectWith: 429}}, wantAttempts: 3, wantStatus: 429},
		{name: "key already used", attempts: []attempt{{rejectWith: 409}}, wantAttempts: 1, wantStatus: 409},
		{name: "400", attempts: []attempt{{status: 400}}, wantAttempts: 1, wantProcessed: 1, wantStatus: 400},
		{name: "processed but slow", attempts: []attempt{{hang: true}, {}}, wantAttempts: 2, wantProcessed: 1, wantUnconfirmed: true, wantStatus: 409},
		{name: "processed but slow, then 401", attempts: []attempt{{hang: true}, {rejectWith: 401}}, wantAttempts: 2, wantProcessed: 1, wantUnconfirmed: true, wantStatus: 401},
		{name: "processed but slow, then 429", attempts: []attempt{{hang: true}, {rejectWith: 429}, {rejectWith: 429}}, wantAttempts: 3, wantProcessed: 1, wantUnconfirmed: true, wantStatus: 429},
		{name: "500 after processing", attempts: []attempt{{status: 500}, {}}, wantAttempts: 2, wantProcessed: 1, wantUnconfirmed: true, wantStatus: 409},
		{name: "500 every time", attempts: []attempt{{rejectWith: 500}, {rejectWith: 500}, {rejectWith: 500}}, wantAttempts: 3, wantUnconfirmed: true, wantStatus: 500},
	}

	for _, key := range []string{"", " \t", "my-key"} {
		for _, tt := range tests {
			t.Run("key="+key+"/"+tt.name, func(t *testing.T) {
				var mu sync.Mutex
				var keys, bodies []string
				claimed := map[string]bool{}
				processed := 0
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					body, _ := io.ReadAll(r.Body)
					key := r.Header.Get("Idempotency-Key")
					mu.Lock()
					keys = append(keys, key)
					bodies = append(bodies, string(body))
					if len(keys) > len(tt.attempts) {
						mu.Unlock()
						return
					}
					a := tt.attempts[len(keys)-1]
					status := a.rejectWith
					if status == 0 && !a.drop {
						status = a.status
						if claimed[key] {
							status = http.StatusConflict
						} else {
							claimed[key] = true
							processed++
						}
					}
					mu.Unlock()

					if a.drop {
						panic(http.ErrAbortHandler)
					}
					if a.hang {
						<-r.Context().Done()
					} else if status != 0 {
						w.WriteHeader(status)
					}
				}))
				client := NewClient("test-key", WithBaseURL(server.URL), WithHTTPClient(&http.Client{Timeout: 200 * time.Millisecond}))
				err := client.SendTransactional(context.Background(), SendTransactionalRequest{Email: "a@b.com", TransactionalID: "abc", IdempotencyKey: key})
				server.Close()

				if len(keys) != tt.wantAttempts || processed != tt.wantProcessed {
					t.Errorf("attempts = %d, processed = %d, want %d and %d", len(keys), processed, tt.wantAttempts, tt.wantProcessed)
				}
				for _, got := range keys {
					if got == "" || got != keys[0] || (key == "my-key" && got != key) {
						t.Errorf("keys = %q, want one shared key", keys)
					}
				}
				for _, got := range bodies {
					if got == "" || got != bodies[0] {
						t.Errorf("bodies = %q, want the full body on every attempt", bodies)
					}
				}
				if got := errors.Is(err, ErrSendUnconfirmed); got != tt.wantUnconfirmed {
					t.Errorf("unconfirmed = %v, want %v (err: %v)", got, tt.wantUnconfirmed, err)
				}
				status := 0
				var apiErr *APIError
				if errors.As(err, &apiErr) {
					status = apiErr.StatusCode
				}
				if status != tt.wantStatus || (err != nil) != (tt.wantStatus != 0) {
					t.Errorf("err = %v with status %d, want status %d", err, status, tt.wantStatus)
				}
			})
		}
	}
}

func TestSend_TransportErrors(t *testing.T) {
	tests := []struct {
		name            string
		status          int // hang when zero
		refuse          bool
		cancelFirst     bool
		cancelInFlight  bool
		cancelInBackoff bool
		wantErr         error
		wantUnconfirmed bool
	}{
		{name: "connection refused", refuse: true},
		{name: "canceled before the call", cancelFirst: true, wantErr: context.Canceled},
		{name: "canceled after a 429", status: 429, cancelInBackoff: true, wantErr: context.Canceled},
		{name: "canceled after a 500", status: 500, cancelInBackoff: true, wantErr: context.Canceled, wantUnconfirmed: true},
		{name: "canceled in flight", cancelInFlight: true, wantErr: context.Canceled, wantUnconfirmed: true},
		{name: "timed out every time", wantErr: context.DeadlineExceeded, wantUnconfirmed: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			origSleep := sleep
			sleep = func(ctx context.Context, _ time.Duration) error {
				if tt.cancelInBackoff {
					cancel()
				}
				return ctx.Err()
			}
			defer func() { sleep = origSleep }()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				if tt.cancelInFlight {
					cancel()
				}
				if tt.status == 0 {
					<-r.Context().Done()
					return
				}
				w.WriteHeader(tt.status)
			}))
			defer server.Close()
			if tt.refuse {
				server.Close()
			}
			if tt.cancelFirst {
				cancel()
			}

			client := NewClient("test-key", WithBaseURL(server.URL), WithHTTPClient(&http.Client{Timeout: 100 * time.Millisecond}))
			err := client.SendEvent(ctx, SendEventRequest{Email: "a@b.com", EventName: "signup"})

			if err == nil || (tt.wantErr != nil && !errors.Is(err, tt.wantErr)) {
				t.Errorf("err = %v, want %v", err, tt.wantErr)
			}
			if got := errors.Is(err, ErrSendUnconfirmed); got != tt.wantUnconfirmed {
				t.Errorf("unconfirmed = %v, want %v (err: %v)", got, tt.wantUnconfirmed, err)
			}
		})
	}
}

func TestSend_CountsDroppedReusedConnection(t *testing.T) {
	origSleep := sleep
	sleep = func(context.Context, time.Duration) error { return nil }
	defer func() { sleep = origSleep }()

	for _, status := range []int{409, 429} {
		var mu sync.Mutex
		var addrs []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			mu.Lock()
			defer mu.Unlock()
			addrs = append(addrs, r.RemoteAddr)
			switch len(addrs) {
			case 1:
			case 2:
				panic(http.ErrAbortHandler)
			default:
				w.WriteHeader(status)
			}
		}))
		client := NewClient("test-key", WithBaseURL(server.URL))

		if err := client.SendEvent(context.Background(), SendEventRequest{Email: "a@b.com", EventName: "signup"}); err != nil {
			t.Fatal(err)
		}
		err := client.SendEvent(context.Background(), SendEventRequest{Email: "a@b.com", EventName: "signup", IdempotencyKey: "my-key"})
		server.Close()

		if addrs[0] != addrs[1] {
			t.Fatal("connection was not reused")
		}
		var apiErr *APIError
		if !errors.Is(err, ErrSendUnconfirmed) || !errors.As(err, &apiErr) || apiErr.StatusCode != status {
			t.Errorf("err = %v, want ErrSendUnconfirmed and a %d", err, status)
		}
	}
}

func TestSend_RetriesWithoutReadingBody(t *testing.T) {
	origSleep := sleep
	sleep = func(context.Context, time.Duration) error { return nil }
	defer func() { sleep = origSleep }()

	var mu sync.Mutex
	var keys []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		mu.Lock()
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		first := len(keys) == 1
		mu.Unlock()
		if first {
			w.WriteHeader(http.StatusInternalServerError)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}
	}))
	defer server.Close()
	client := NewClient("test-key", WithBaseURL(server.URL), WithHTTPClient(&http.Client{}))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	for range 2 {
		if err := client.SendEvent(ctx, SendEventRequest{Email: "a@b.com", EventName: "signup"}); err != nil {
			t.Fatal(err)
		}
	}
	if len(keys) != 3 || keys[0] != keys[1] || keys[1] == keys[2] {
		t.Errorf("keys = %q, want one key per call", keys)
	}
}
