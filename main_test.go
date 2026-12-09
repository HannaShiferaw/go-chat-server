package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testServer(t *testing.T) (*server, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "chat.json")
	store, err := newStore(path)
	if err != nil {
		t.Fatalf("newStore: %v", err)
	}
	return &server{store: store, hub: newHub()}, path
}

func doJSON(t *testing.T, srv *server, method, path, token, body string) (int, map[string]any) {
	t.Helper()
	var rdr *strings.Reader
	if body == "" {
		rdr = strings.NewReader("")
	} else {
		rdr = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rdr)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func registerAndLogin(t *testing.T, srv *server, username string) string {
	t.Helper()
	code, _ := doJSON(t, srv, "POST", "/api/register", "", fmt.Sprintf(`{"username":%q,"password":"secret123"}`, username))
	if code != http.StatusCreated {
		t.Fatalf("register %s: got %d", username, code)
	}
	code, out := doJSON(t, srv, "POST", "/api/login", "", fmt.Sprintf(`{"username":%q,"password":"secret123"}`, username))
	if code != http.StatusOK {
		t.Fatalf("login %s: got %d", username, code)
	}
	token, _ := out["token"].(string)
	if token == "" {
		t.Fatal("login returned no token")
	}
	return token
}

func TestHealth(t *testing.T) {
	srv, _ := testServer(t)
	req := httptest.NewRequest("GET", "/health", nil)
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("health: got %d", rec.Code)
	}
}

func TestRegisterLoginAndBadLogin(t *testing.T) {
	srv, _ := testServer(t)

	// Bad username and short password are refused.
	code, _ := doJSON(t, srv, "POST", "/api/register", "", `{"username":"a!","password":"secret123"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("bad username: got %d, want 400", code)
	}
	code, _ = doJSON(t, srv, "POST", "/api/register", "", `{"username":"hana","password":"abc"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("short password: got %d, want 400", code)
	}

	// Register works, registering the same name again does not.
	code, _ = doJSON(t, srv, "POST", "/api/register", "", `{"username":"hana","password":"secret123"}`)
	if code != http.StatusCreated {
		t.Fatalf("register: got %d, want 201", code)
	}
	code, _ = doJSON(t, srv, "POST", "/api/register", "", `{"username":"hana","password":"otherpass"}`)
	if code != http.StatusConflict {
		t.Fatalf("duplicate register: got %d, want 409", code)
	}

	// Wrong password is refused, right password gives a token.
	code, _ = doJSON(t, srv, "POST", "/api/login", "", `{"username":"hana","password":"wrongpass"}`)
	if code != http.StatusUnauthorized {
		t.Fatalf("wrong password: got %d, want 401", code)
	}
	code, out := doJSON(t, srv, "POST", "/api/login", "", `{"username":"hana","password":"secret123"}`)
	if code != http.StatusOK || out["token"] == "" {
		t.Fatalf("login: got %d, token %v", code, out["token"])
	}
}

func TestAuthRequired(t *testing.T) {
	srv, _ := testServer(t)
	for _, path := range []string{"/api/rooms", "/api/rooms/GENERAL/messages"} {
		code, _ := doJSON(t, srv, "GET", path, "", "")
		if code != http.StatusUnauthorized {
			t.Fatalf("GET %s without login: got %d, want 401", path, code)
		}
	}
	code, _ := doJSON(t, srv, "POST", "/api/rooms/GENERAL/messages", "", `{"content":"hi"}`)
	if code != http.StatusUnauthorized {
		t.Fatalf("POST message without login: got %d, want 401", code)
	}
}

func TestRooms(t *testing.T) {
	srv, _ := testServer(t)
	token := registerAndLogin(t, srv, "hana")

	// The two seeded rooms are there.
	req := httptest.NewRequest("GET", "/api/rooms", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list rooms: got %d", rec.Code)
	}
	var rooms []Room
	if err := json.Unmarshal(rec.Body.Bytes(), &rooms); err != nil {
		t.Fatalf("list rooms: %v", err)
	}
	if len(rooms) != 2 {
		t.Fatalf("rooms: got %d, want 2 seeded rooms", len(rooms))
	}

	// Make a room, then the same code again is refused.
	code, out := doJSON(t, srv, "POST", "/api/rooms", token, `{"name":"Coffee Talk"}`)
	if code != http.StatusCreated {
		t.Fatalf("create room: got %d (%v)", code, out)
	}
	if out["code"] != "COFFEETALK" {
		t.Fatalf("room code: got %v, want COFFEETALK", out["code"])
	}
	code, _ = doJSON(t, srv, "POST", "/api/rooms", token, `{"name":"Coffee Talk"}`)
	if code != http.StatusConflict {
		t.Fatalf("duplicate room: got %d, want 409", code)
	}
	code, _ = doJSON(t, srv, "POST", "/api/rooms", token, `{"name":""}`)
	if code != http.StatusBadRequest {
		t.Fatalf("empty room name: got %d, want 400", code)
	}
}

func TestSendAndReadMessages(t *testing.T) {
	srv, _ := testServer(t)
	token := registerAndLogin(t, srv, "hana")

	// The welcome message is already in General.
	code, _ := doJSON(t, srv, "GET", "/api/rooms/GENERAL/messages", token, "")
	if code != http.StatusOK {
		t.Fatalf("history: got %d", code)
	}

	// Send a message and read it back.
	code, out := doJSON(t, srv, "POST", "/api/rooms/GENERAL/messages", token, `{"content":"hello everyone"}`)
	if code != http.StatusCreated {
		t.Fatalf("send: got %d (%v)", code, out)
	}
	if out["username"] != "hana" || out["content"] != "hello everyone" {
		t.Fatalf("sent message: %#v", out)
	}

	req := httptest.NewRequest("GET", "/api/rooms/GENERAL/messages", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	var msgs []Message
	if err := json.Unmarshal(rec.Body.Bytes(), &msgs); err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(msgs) != 2 || msgs[1].Content != "hello everyone" {
		t.Fatalf("history: got %d messages, last %#v", len(msgs), msgs)
	}

	// Bad messages are refused, and unknown rooms are 404.
	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"content":""}`, http.StatusBadRequest},
		{`{"content":"` + strings.Repeat("x", 1001) + `"}`, http.StatusBadRequest},
	} {
		code, _ := doJSON(t, srv, "POST", "/api/rooms/GENERAL/messages", token, tc.body)
		if code != tc.want {
			t.Fatalf("send %q: got %d, want %d", tc.body[:20], code, tc.want)
		}
	}
	code, _ = doJSON(t, srv, "POST", "/api/rooms/NOPE/messages", token, `{"content":"hi"}`)
	if code != http.StatusNotFound {
		t.Fatalf("unknown room send: got %d, want 404", code)
	}
	code, _ = doJSON(t, srv, "GET", "/api/rooms/NOPE/messages", token, "")
	if code != http.StatusNotFound {
		t.Fatalf("unknown room history: got %d, want 404", code)
	}
}

func TestLiveEvents(t *testing.T) {
	srv, _ := testServer(t)
	token := registerAndLogin(t, srv, "hana")

	// Open a live stream, then send a message and check it arrives.
	ts := httptest.NewServer(srv.routes())
	defer ts.Close()

	events := make(chan string, 4)
	var streamResp *http.Response
	go func() {
		resp, err := http.Get(ts.URL + "/api/events?room=GENERAL&token=" + token)
		if err != nil {
			return
		}
		streamResp = resp
		defer resp.Body.Close()
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "data: ") {
				events <- strings.TrimPrefix(line, "data: ")
			}
		}
	}()

	// Give the stream a moment to connect.
	deadline := time.Now().Add(2 * time.Second)
	for streamResp == nil && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}

	req, _ := http.NewRequest("POST", ts.URL+"/api/rooms/GENERAL/messages", bytes.NewBufferString(`{"content":"live hello"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send: got %d", resp.StatusCode)
	}

	select {
	case raw := <-events:
		var msg Message
		if err := json.Unmarshal([]byte(raw), &msg); err != nil {
			t.Fatalf("live event: %v", err)
		}
		if msg.Content != "live hello" || msg.Username != "hana" {
			t.Fatalf("live event: %#v", msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no live event arrived within 5 seconds")
	}

	// Close the stream before closing the test server, or the
	// server waits forever for the open stream to finish.
	if streamResp != nil {
		streamResp.Body.Close()
	}
}

func TestPersistenceAcrossRestart(t *testing.T) {
	srv, path := testServer(t)
	token := registerAndLogin(t, srv, "hana")
	code, _ := doJSON(t, srv, "POST", "/api/rooms", token, `{"name":"Saved Room"}`)
	if code != http.StatusCreated {
		t.Fatalf("create room: got %d", code)
	}
	code, _ = doJSON(t, srv, "POST", "/api/rooms/SAVEDROOM/messages", token, `{"content":"still here after restart"}`)
	if code != http.StatusCreated {
		t.Fatalf("send: got %d", code)
	}

	// A fresh store on the same file sees everything.
	fresh, err := newStore(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if fresh.UserForToken(token) != "hana" {
		t.Fatal("login token did not survive a restart")
	}
	rooms := fresh.ListRooms()
	if len(rooms) != 3 {
		t.Fatalf("rooms after reload: got %d, want 3", len(rooms))
	}
	msgs, err := fresh.MessagesForRoom("SAVEDROOM", 200)
	if err != nil || len(msgs) != 1 || msgs[0].Content != "still here after restart" {
		t.Fatalf("messages after reload: %v, err %v", msgs, err)
	}

	// The data file really exists on disk.
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("chat.json missing: %v", err)
	}
}

func TestMethodNotAllowedAndUnknownPage(t *testing.T) {
	srv, _ := testServer(t)
	token := registerAndLogin(t, srv, "hana")
	code, _ := doJSON(t, srv, "DELETE", "/api/rooms", token, "")
	if code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE rooms: got %d, want 405", code)
	}
	req := httptest.NewRequest("GET", "/no-such-page", nil)
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown page: got %d, want 404", rec.Code)
	}
}
