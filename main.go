package main

import (
    "encoding/json"
    "fmt"
    "log"
    "net/http"
    "os"
    "sync"
    "time"

    "github.com/gorilla/websocket"
)

var upgrader = websocket.Upgrader{
    CheckOrigin: func(r *http.Request) bool { return true },
}

type Message struct {
    Username string `json:"username"`
    Text     string `json:"text"`
    Time     string `json:"time"`
}

type Client struct {
    conn *websocket.Conn
    send chan Message
}

type Hub struct {
    mu        sync.Mutex
    clients   map[*Client]bool
    register  chan *Client
    unregister chan *Client
}

func newHub() *Hub {
    return &Hub{
        clients:   make(map[*Client]bool),
        register:  make(chan *Client),
        unregister: make(chan *Client),
    }
}

func (h *Hub) run() {
    for {
        select {
        case client := <-h.register:
            h.mu.Lock()
            h.clients[client] = true
            h.mu.Unlock()
        case client := <-h.unregister:
            h.mu.Lock()
            if _, ok := h.clients[client]; ok {
                delete(h.clients, client)
                close(client.send)
            }
            h.mu.Unlock()
        }
    }
}

func (h *Hub) broadcastMessage(msg Message) {
    h.mu.Lock()
    defer h.mu.Unlock()

    for client := range h.clients {
        select {
        case client.send <- msg:
        default:
            close(client.send)
            delete(h.clients, client)
        }
    }
}

func (c *Client) writePump() {
    for msg := range c.send {
        if err := c.conn.WriteJSON(msg); err != nil {
            log.Printf("write error: %v", err)
            return
        }
    }
}

func serveHome(w http.ResponseWriter, r *http.Request) {
    if r.URL.Path != "/" {
        http.NotFound(w, r)
        return
    }

    page, err := os.ReadFile("index.html")
    if err != nil {
        http.Error(w, "index.html not found", http.StatusInternalServerError)
        return
    }

    w.Header().Set("Content-Type", "text/html; charset=utf-8")
    _, _ = w.Write(page)
}

func handleWebSocket(hub *Hub) http.HandlerFunc {
    return func(w http.ResponseWriter, r *http.Request) {
        conn, err := upgrader.Upgrade(w, r, nil)
        if err != nil {
            log.Printf("upgrade failed: %v", err)
            return
        }

        client := &Client{
            conn: conn,
            send: make(chan Message, 256),
        }

        hub.register <- client
        go client.writePump()

        defer func() {
            hub.unregister <- client
            _ = conn.Close()
        }()

        for {
            _, rawMessage, err := conn.ReadMessage()
            if err != nil {
                log.Printf("read error: %v", err)
                return
            }

            var msg Message
            if err := json.Unmarshal(rawMessage, &msg); err != nil {
                log.Printf("bad message: %v", err)
                continue
            }

            if msg.Username == "" {
                msg.Username = "Anonymous"
            }
            if msg.Text == "" {
                continue
            }

            msg.Time = time.Now().Format(time.RFC3339)
            hub.broadcastMessage(msg)
        }
    }
}

func main() {
    hub := newHub()
    go hub.run()

    http.HandleFunc("/", serveHome)
    http.HandleFunc("/ws", handleWebSocket(hub))

    addr := ":8080"
    log.Printf("chat server started on http://localhost%s", addr)
    if err := http.ListenAndServe(addr, nil); err != nil {
        log.Fatal(err)
    }

    fmt.Println("Server is running")
}
