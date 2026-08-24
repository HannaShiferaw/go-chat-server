package main

import (
    "database/sql"
    "encoding/json"
    "fmt"
    "log"
    "net/http"
    "os"
    "strings"
    "sync"
    "time"

    "github.com/gorilla/websocket"
    _ "github.com/lib/pq"
)

var upgrader = websocket.Upgrader{
    CheckOrigin: func(r *http.Request) bool { return true },
}

type User struct {
    Username string `json:"username"`
}

type Room struct {
    ID   int    `json:"id"`
    Name string `json:"name"`
    Code string `json:"code"`
}

type Message struct {
    ID        int       `json:"id"`
    RoomID    int       `json:"room_id"`
    Username  string    `json:"username"`
    Content   string    `json:"content"`
    CreatedAt time.Time `json:"created_at"`
}

type Client struct {
    conn     *websocket.Conn
    roomCode string
    username string
    send     chan Message
}

type Hub struct {
    mu      sync.Mutex
    clients map[*Client]bool
    rooms   map[string]map[*Client]bool
}

func newHub() *Hub {
    return &Hub{
        clients: make(map[*Client]bool),
        rooms:   make(map[string]map[*Client]bool),
    }
}

func (h *Hub) register(client *Client) {
    h.mu.Lock()
    defer h.mu.Unlock()
    h.clients[client] = true
    if _, ok := h.rooms[client.roomCode]; !ok {
        h.rooms[client.roomCode] = make(map[*Client]bool)
    }
    h.rooms[client.roomCode][client] = true
}

func (h *Hub) unregister(client *Client) {
    h.mu.Lock()
    defer h.mu.Unlock()
    delete(h.clients, client)
    if roomClients, ok := h.rooms[client.roomCode]; ok {
        delete(roomClients, client)
        if len(roomClients) == 0 {
            delete(h.rooms, client.roomCode)
        }
    }
    close(client.send)
}

func (h *Hub) broadcast(roomCode string, msg Message) {
    h.mu.Lock()
    defer h.mu.Unlock()

    for client := range h.rooms[roomCode] {
        select {
        case client.send <- msg:
        default:
            delete(h.rooms[roomCode], client)
            delete(h.clients, client)
        }
    }
}

func (c *Client) writePump() {
    defer c.conn.Close()
    for msg := range c.send {
        if err := c.conn.WriteJSON(msg); err != nil {
            log.Printf("write error: %v", err)
            return
        }
    }
}

func openDB() (*sql.DB, error) {
    dbURL := os.Getenv("DB_URL")
    if dbURL == "" {
        dbURL = "postgres://postgres:postgres@localhost:5432/chatdb?sslmode=disable"
    }
    return sql.Open("postgres", dbURL)
}

func getRoomByCode(db *sql.DB, code string) (Room, error) {
    row := db.QueryRow("SELECT id, name, code FROM rooms WHERE lower(code) = lower($1)", code)
    var room Room
    err := row.Scan(&room.ID, &room.Name, &room.Code)
    return room, err
}

func listRooms(db *sql.DB) ([]Room, error) {
    rows, err := db.Query("SELECT id, name, code FROM rooms ORDER BY id ASC")
    if err != nil {
        return nil, err
    }
    defer rows.Close()

    var rooms []Room
    for rows.Next() {
        var room Room
        if err := rows.Scan(&room.ID, &room.Name, &room.Code); err != nil {
            return nil, err
        }
        rooms = append(rooms, room)
    }
    return rooms, rows.Err()
}

func listMessages(db *sql.DB, roomID int) ([]Message, error) {
    rows, err := db.Query("SELECT id, room_id, username, content, created_at FROM messages WHERE room_id = $1 ORDER BY created_at ASC LIMIT 200", roomID)
    if err != nil {
        return nil, err
    }
    defer rows.Close()

    var messages []Message
    for rows.Next() {
        var msg Message
        if err := rows.Scan(&msg.ID, &msg.RoomID, &msg.Username, &msg.Content, &msg.CreatedAt); err != nil {
            return nil, err
        }
        messages = append(messages, msg)
    }
    return messages, rows.Err()
}

func saveMessage(db *sql.DB, roomID int, username, content string) (Message, error) {
    var msg Message
    err := db.QueryRow(
        "INSERT INTO messages (room_id, username, content) VALUES ($1, $2, $3) RETURNING id, room_id, username, content, created_at",
        roomID, username, content,
    ).Scan(&msg.ID, &msg.RoomID, &msg.Username, &msg.Content, &msg.CreatedAt)
    return msg, err
}

func writeJSON(w http.ResponseWriter, status int, v any) {
    w.Header().Set("Content-Type", "application/json")
    w.WriteHeader(status)
    _ = json.NewEncoder(w).Encode(v)
}

func enableCORS(next http.Handler) http.Handler {
    return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        w.Header().Set("Access-Control-Allow-Origin", os.Getenv("CORS_ORIGIN"))
        w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
        w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
        if r.Method == http.MethodOptions {
            w.WriteHeader(http.StatusOK)
            return
        }
        next.ServeHTTP(w, r)
    })
}

func main() {
    db, err := openDB()
    if err != nil {
        log.Fatal("failed to connect to db: ", err)
    }
    defer db.Close()

    if err := db.Ping(); err != nil {
        log.Fatal("db ping failed: ", err)
    }

    hub := newHub()

    http.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
        writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
    })

    http.HandleFunc("/api/rooms", func(w http.ResponseWriter, r *http.Request) {
        if r.Method != http.MethodGet {
            http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
            return
        }

        rooms, err := listRooms(db)
        if err != nil {
            http.Error(w, err.Error(), http.StatusInternalServerError)
            return
        }
        writeJSON(w, http.StatusOK, rooms)
    })

    http.HandleFunc("/api/rooms/messages", func(w http.ResponseWriter, r *http.Request) {
        code := strings.TrimSpace(r.URL.Query().Get("room"))
        if code == "" {
            http.Error(w, "room query param is required", http.StatusBadRequest)
            return
        }

        room, err := getRoomByCode(db, code)
        if err != nil {
            http.Error(w, "room not found", http.StatusNotFound)
            return
        }

        messages, err := listMessages(db, room.ID)
        if err != nil {
            http.Error(w, err.Error(), http.StatusInternalServerError)
            return
        }
        writeJSON(w, http.StatusOK, messages)
    })

    http.HandleFunc("/api/messages", func(w http.ResponseWriter, r *http.Request) {
        if r.Method != http.MethodPost {
            http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
            return
        }

        var payload struct {
            RoomCode string `json:"room_code"`
            Username string `json:"username"`
            Content  string `json:"content"`
        }

        if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
            http.Error(w, "invalid JSON", http.StatusBadRequest)
            return
        }

        payload.Username = strings.TrimSpace(payload.Username)
        payload.Content = strings.TrimSpace(payload.Content)
        payload.RoomCode = strings.TrimSpace(payload.RoomCode)

        if payload.Username == "" || payload.Content == "" || payload.RoomCode == "" {
            http.Error(w, "username, room_code, and content are required", http.StatusBadRequest)
            return
        }

        room, err := getRoomByCode(db, payload.RoomCode)
        if err != nil {
            http.Error(w, "room not found", http.StatusNotFound)
            return
        }

        msg, err := saveMessage(db, room.ID, payload.Username, payload.Content)
        if err != nil {
            http.Error(w, err.Error(), http.StatusInternalServerError)
            return
        }

        hub.broadcast(room.Code, msg)
        writeJSON(w, http.StatusCreated, msg)
    })

    http.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
        roomCode := strings.TrimSpace(r.URL.Query().Get("room"))
        username := strings.TrimSpace(r.URL.Query().Get("user"))
        if roomCode == "" || username == "" {
            http.Error(w, "room and user params are required", http.StatusBadRequest)
            return
        }

        _, err := getRoomByCode(db, roomCode)
        if err != nil {
            http.Error(w, "room not found", http.StatusNotFound)
            return
        }

        conn, err := upgrader.Upgrade(w, r, nil)
        if err != nil {
            log.Printf("upgrade error: %v", err)
            return
        }

        client := &Client{
            conn:     conn,
            roomCode: roomCode,
            username: username,
            send:     make(chan Message, 256),
        }

        hub.register(client)
        go client.writePump()

        defer func() {
            hub.unregister(client)
            _ = conn.Close()
        }()

        for {
            _, raw, err := conn.ReadMessage()
            if err != nil {
                log.Printf("read error: %v", err)
                return
            }

            var incoming struct {
                Username string `json:"username"`
                Content  string `json:"content"`
            }
            if err := json.Unmarshal(raw, &incoming); err != nil {
                log.Printf("bad JSON: %v", err)
                continue
            }

            incoming.Username = strings.TrimSpace(incoming.Username)
            incoming.Content = strings.TrimSpace(incoming.Content)
            if incoming.Username == "" || incoming.Content == "" {
                continue
            }

            room, err := getRoomByCode(db, roomCode)
            if err != nil {
                log.Printf("room lookup failed: %v", err)
                return
            }

            msg, err := saveMessage(db, room.ID, incoming.Username, incoming.Content)
            if err != nil {
                log.Printf("save message failed: %v", err)
                continue
            }
            hub.broadcast(roomCode, msg)
        }
    })

    mux := http.NewServeMux()
    mux.Handle("/health", enableCORS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
    })))
    mux.Handle("/api/rooms", enableCORS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        if r.Method != http.MethodGet {
            http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
            return
        }
        rooms, err := listRooms(db)
        if err != nil {
            http.Error(w, err.Error(), http.StatusInternalServerError)
            return
        }
        writeJSON(w, http.StatusOK, rooms)
    })))
    mux.Handle("/api/rooms/messages", enableCORS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        code := strings.TrimSpace(r.URL.Query().Get("room"))
        if code == "" {
            http.Error(w, "room query param is required", http.StatusBadRequest)
            return
        }
        room, err := getRoomByCode(db, code)
        if err != nil {
            http.Error(w, "room not found", http.StatusNotFound)
            return
        }
        messages, err := listMessages(db, room.ID)
        if err != nil {
            http.Error(w, err.Error(), http.StatusInternalServerError)
            return
        }
        writeJSON(w, http.StatusOK, messages)
    })))
    mux.Handle("/api/messages", enableCORS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        if r.Method != http.MethodPost {
            http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
            return
        }
        var payload struct {
            RoomCode string `json:"room_code"`
            Username string `json:"username"`
            Content  string `json:"content"`
        }
        if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
            http.Error(w, "invalid JSON", http.StatusBadRequest)
            return
        }
        payload.Username = strings.TrimSpace(payload.Username)
        payload.Content = strings.TrimSpace(payload.Content)
        payload.RoomCode = strings.TrimSpace(payload.RoomCode)
        if payload.Username == "" || payload.Content == "" || payload.RoomCode == "" {
            http.Error(w, "username, room_code, and content are required", http.StatusBadRequest)
            return
        }
        room, err := getRoomByCode(db, payload.RoomCode)
        if err != nil {
            http.Error(w, "room not found", http.StatusNotFound)
            return
        }
        msg, err := saveMessage(db, room.ID, payload.Username, payload.Content)
        if err != nil {
            http.Error(w, err.Error(), http.StatusInternalServerError)
            return
        }
        hub.broadcast(room.Code, msg)
        writeJSON(w, http.StatusCreated, msg)
    })))
    mux.Handle("/ws", enableCORS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        roomCode := strings.TrimSpace(r.URL.Query().Get("room"))
        username := strings.TrimSpace(r.URL.Query().Get("user"))
        if roomCode == "" || username == "" {
            http.Error(w, "room and user params are required", http.StatusBadRequest)
            return
        }
        _, err := getRoomByCode(db, roomCode)
        if err != nil {
            http.Error(w, "room not found", http.StatusNotFound)
            return
        }
        conn, err := upgrader.Upgrade(w, r, nil)
        if err != nil {
            log.Printf("upgrade error: %v", err)
            return
        }
        client := &Client{conn: conn, roomCode: roomCode, username: username, send: make(chan Message, 256)}
        hub.register(client)
        go client.writePump()
        defer func() {
            hub.unregister(client)
            _ = conn.Close()
        }()
        for {
            _, raw, err := conn.ReadMessage()
            if err != nil {
                log.Printf("read error: %v", err)
                return
            }
            var incoming struct {
                Username string `json:"username"`
                Content  string `json:"content"`
            }
            if err := json.Unmarshal(raw, &incoming); err != nil {
                log.Printf("bad JSON: %v", err)
                continue
            }
            incoming.Username = strings.TrimSpace(incoming.Username)
            incoming.Content = strings.TrimSpace(incoming.Content)
            if incoming.Username == "" || incoming.Content == "" {
                continue
            }
            room, err := getRoomByCode(db, roomCode)
            if err != nil {
                log.Printf("room lookup failed: %v", err)
                return
            }
            msg, err := saveMessage(db, room.ID, incoming.Username, incoming.Content)
            if err != nil {
                log.Printf("save message failed: %v", err)
                continue
            }
            hub.broadcast(roomCode, msg)
        }
    })))

    port := os.Getenv("PORT")
    if port == "" {
        port = "8080"
    }
    fmt.Printf("chat API running on :%s\n", port)
    log.Fatal(http.ListenAndServe(":"+port, mux))
}
