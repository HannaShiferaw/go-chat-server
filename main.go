package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// Hub sends new messages live to everyone listening in a room.
// It uses server-sent events, which are part of plain HTTP, so the
// server needs no extra library and no WebSocket handshake.
type Hub struct {
	mu      sync.Mutex
	clients map[string]map[chan Message]bool
}

func newHub() *Hub {
	return &Hub{clients: make(map[string]map[chan Message]bool)}
}

// subscribe returns a channel that gets every new message in the room,
// plus a function to stop listening.
func (h *Hub) subscribe(roomCode string) (chan Message, func()) {
	ch := make(chan Message, 32)
	h.mu.Lock()
	if h.clients[roomCode] == nil {
		h.clients[roomCode] = make(map[chan Message]bool)
	}
	h.clients[roomCode][ch] = true
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.clients[roomCode], ch)
		if len(h.clients[roomCode]) == 0 {
			delete(h.clients, roomCode)
		}
		h.mu.Unlock()
	}
}

func (h *Hub) broadcast(msg Message) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.clients[msg.RoomCode] {
		select {
		case ch <- msg:
		default:
			// A slow listener that never reads is dropped, never blocks
			// everyone else.
			delete(h.clients[msg.RoomCode], ch)
		}
	}
}

type server struct {
	store *Store
	hub   *Hub
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.Header.Get("Content-Type") != "" && !strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		writeError(w, http.StatusBadRequest, "send JSON")
		return false
	}
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return false
	}
	return true
}

// authUser reads the login token from the Authorization header and
// returns the username, or "" when the request is not logged in.
func (s *server) authUser(r *http.Request) string {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	token = strings.TrimSpace(token)
	if token == "" {
		return ""
	}
	return s.store.UserForToken(token)
}

func (s *server) requireAuth(w http.ResponseWriter, r *http.Request) (string, bool) {
	username := s.authUser(r)
	if username == "" {
		writeError(w, http.StatusUnauthorized, "log in first")
		return "", false
	}
	return username, true
}

// cors allows the chat page itself (same origin) and, when the
// CORS_ORIGIN setting names one exact site, that site only. It never
// allows every site, which is what the old code did by returning true
// for any origin.
func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		allowed := os.Getenv("CORS_ORIGIN")
		origin := r.Header.Get("Origin")
		if allowed != "" && origin == allowed {
			w.Header().Set("Access-Control-Allow-Origin", allowed)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusOK)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if err := s.store.Register(strings.TrimSpace(body.Username), body.Password); err != nil {
		if errors.Is(err, errUserExists) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"status": "registered"})
}

func (s *server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	token, err := s.store.Login(strings.TrimSpace(body.Username), body.Password)
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": token, "username": body.Username})
}

func (s *server) handleLogout(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	s.store.Logout(strings.TrimSpace(token))
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged out"})
}

func (s *server) handleRooms(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAuth(w, r); !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.store.ListRooms())
	case http.MethodPost:
		var body struct {
			Name string `json:"name"`
			Code string `json:"code"`
		}
		if !decodeBody(w, r, &body) {
			return
		}
		room, err := s.store.CreateRoom(body.Name, body.Code)
		if err != nil {
			if errors.Is(err, errRoomExists) {
				writeError(w, http.StatusConflict, err.Error())
				return
			}
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, room)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *server) handleRoomMessages(w http.ResponseWriter, r *http.Request) {
	username, ok := s.requireAuth(w, r)
	if !ok {
		return
	}
	code := strings.TrimSpace(r.PathValue("code"))
	if code == "" {
		writeError(w, http.StatusBadRequest, "room code is required")
		return
	}
	switch r.Method {
	case http.MethodGet:
		msgs, err := s.store.MessagesForRoom(code, 200)
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, msgs)
	case http.MethodPost:
		var body struct {
			Content string `json:"content"`
		}
		if !decodeBody(w, r, &body) {
			return
		}
		msg, err := s.store.AddMessage(code, username, body.Content)
		if err != nil {
			if errors.Is(err, errRoomNotFound) {
				writeError(w, http.StatusNotFound, err.Error())
				return
			}
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.hub.broadcast(msg)
		writeJSON(w, http.StatusCreated, msg)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleEvents streams new messages live to the browser. The token
// comes in the address because a browser live stream cannot set
// headers. It is the same token login gives you, and it is checked
// exactly the same way.
func (s *server) handleEvents(w http.ResponseWriter, r *http.Request) {
	username := s.store.UserForToken(strings.TrimSpace(r.URL.Query().Get("token")))
	if username == "" {
		writeError(w, http.StatusUnauthorized, "log in first")
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("room"))
	if _, ok := s.store.RoomByCode(code); !ok {
		writeError(w, http.StatusNotFound, "room not found")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "live updates are not supported here")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, ": connected as %s\n\n", username)
	flusher.Flush()

	ch, stop := s.hub.subscribe(strings.ToUpper(code))
	defer stop()
	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			fmt.Fprint(w, ": heartbeat\n\n")
			flusher.Flush()
		case msg := <-ch:
			raw, err := json.Marshal(msg)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "data: %s\n\n", raw)
			flusher.Flush()
		}
	}
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /api/register", s.handleRegister)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.handleLogout)
	mux.HandleFunc("/api/rooms", s.handleRooms)
	mux.HandleFunc("/api/rooms/{code}/messages", s.handleRoomMessages)
	mux.HandleFunc("GET /api/events", s.handleEvents)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		http.ServeFile(w, r, "index.html")
	})
	return cors(mux)
}

func main() {
	store, err := newStore(dataFilePath())
	if err != nil {
		log.Fatal("cannot open chat data: ", err)
	}
	srv := &server{store: store, hub: newHub()}

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	log.Printf("chat server started on http://localhost:%s", port)
	log.Fatal(http.ListenAndServe(":"+port, srv.routes()))
}
