package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// User is one account. The password is never stored, only its salted hash.
type User struct {
	Username     string `json:"username"`
	Salt         string `json:"salt"`
	PasswordHash string `json:"password_hash"`
}

// Room is one chat room. Code is the short uppercase name people join by.
type Room struct {
	ID        int       `json:"id"`
	Name      string    `json:"name"`
	Code      string    `json:"code"`
	CreatedAt time.Time `json:"created_at"`
}

// Message is one chat message, kept forever in the file.
type Message struct {
	ID        int       `json:"id"`
	RoomCode  string    `json:"room_code"`
	Username  string    `json:"username"`
	Content   string    `json:"content"`
	CreatedAt time.Time `json:"created_at"`
}

// Session is a login token. It lives in the same file so a restart
// does not log everyone out.
type Session struct {
	Token     string    `json:"token"`
	Username  string    `json:"username"`
	CreatedAt time.Time `json:"created_at"`
}

type storeData struct {
	Users      []User    `json:"users"`
	Rooms      []Room    `json:"rooms"`
	Messages   []Message `json:"messages"`
	Sessions   []Session `json:"sessions"`
	NextRoomID int       `json:"next_room_id"`
	NextMsgID  int       `json:"next_message_id"`
}

// Store keeps everything in one JSON file and writes it safely
// (write to a temp file, then rename) so a crash cannot corrupt it.
type Store struct {
	mu   sync.Mutex
	path string
	data storeData
}

func newStore(path string) (*Store, error) {
	s := &Store{path: path}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) load() error {
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		s.data = storeData{NextRoomID: 1, NextMsgID: 1}
		s.seed()
		return s.saveLocked()
	}
	if err != nil {
		return err
	}
	if len(raw) == 0 {
		s.data = storeData{NextRoomID: 1, NextMsgID: 1}
		s.seed()
		return s.saveLocked()
	}
	if err := json.Unmarshal(raw, &s.data); err != nil {
		return fmt.Errorf("chat data file is broken: %w", err)
	}
	if s.data.NextRoomID < 1 {
		s.data.NextRoomID = len(s.data.Rooms) + 1
	}
	if s.data.NextMsgID < 1 {
		s.data.NextMsgID = len(s.data.Messages) + 1
	}
	return nil
}

// seed makes the two rooms every fresh chat starts with.
func (s *Store) seed() {
	now := time.Now().UTC()
	for _, r := range []struct{ name, code, welcome string }{
		{"General", "GENERAL", "Welcome to General! Say hello."},
		{"Support", "SUPPORT", "Welcome to Support! Ask your question here."},
	} {
		room := Room{ID: s.data.NextRoomID, Name: r.name, Code: r.code, CreatedAt: now}
		s.data.NextRoomID++
		s.data.Rooms = append(s.data.Rooms, room)
		s.data.Messages = append(s.data.Messages, Message{
			ID: s.data.NextMsgID, RoomCode: r.code, Username: "System",
			Content: r.welcome, CreatedAt: now,
		})
		s.data.NextMsgID++
	}
}

func (s *Store) saveLocked() error {
	raw, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// --- users and logins ---

var errUserExists = errors.New("username is already taken")
var errBadLogin = errors.New("wrong username or password")

func validUsername(name string) bool {
	if len(name) < 3 || len(name) > 20 {
		return false
	}
	for _, c := range name {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

func hashPassword(password, salt string) string {
	sum := sha256.Sum256([]byte(salt + ":" + password))
	return hex.EncodeToString(sum[:])
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (s *Store) Register(username, password string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validUsername(username) {
		return errors.New("username must be 3 to 20 letters, numbers, _ or -")
	}
	if len(password) < 4 {
		return errors.New("password must be at least 4 characters")
	}
	for _, u := range s.data.Users {
		if strings.EqualFold(u.Username, username) {
			return errUserExists
		}
	}
	salt, err := randomHex(16)
	if err != nil {
		return err
	}
	s.data.Users = append(s.data.Users, User{
		Username: username, Salt: salt, PasswordHash: hashPassword(password, salt),
	})
	return s.saveLocked()
}

func (s *Store) Login(username, password string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.data.Users {
		if strings.EqualFold(u.Username, username) {
			if hashPassword(password, u.Salt) != u.PasswordHash {
				return "", errBadLogin
			}
			token, err := randomHex(32)
			if err != nil {
				return "", err
			}
			s.data.Sessions = append(s.data.Sessions, Session{
				Token: token, Username: u.Username, CreatedAt: time.Now().UTC(),
			})
			if err := s.saveLocked(); err != nil {
				return "", err
			}
			return token, nil
		}
	}
	return "", errBadLogin
}

// UserForToken returns the username a login token belongs to, or "".
func (s *Store) UserForToken(token string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range s.data.Sessions {
		if sess.Token == token {
			return sess.Username
		}
	}
	return ""
}

func (s *Store) Logout(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.data.Sessions[:0]
	for _, sess := range s.data.Sessions {
		if sess.Token != token {
			kept = append(kept, sess)
		}
	}
	s.data.Sessions = kept
	_ = s.saveLocked()
}

// --- rooms ---

var errRoomExists = errors.New("a room with that code already exists")
var errRoomNotFound = errors.New("room not found")

func (s *Store) ListRooms() []Room {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Room, len(s.data.Rooms))
	copy(out, s.data.Rooms)
	return out
}

func (s *Store) RoomByCode(code string) (Room, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.data.Rooms {
		if strings.EqualFold(r.Code, code) {
			return r, true
		}
	}
	return Room{}, false
}

// codeFromName turns a room name into a short uppercase code.
func codeFromName(name string) string {
	var b strings.Builder
	for _, c := range strings.ToUpper(name) {
		if c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			b.WriteRune(c)
		}
		if b.Len() >= 12 {
			break
		}
	}
	return b.String()
}

func (s *Store) CreateRoom(name, code string) (Room, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 50 {
		return Room{}, errors.New("room name is required and must be under 50 characters")
	}
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" {
		code = codeFromName(name)
	}
	if code == "" || len(code) > 12 {
		return Room{}, errors.New("room code must be 1 to 12 letters or numbers")
	}
	for _, c := range code {
		if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return Room{}, errors.New("room code can only have letters and numbers")
		}
	}
	for _, r := range s.data.Rooms {
		if r.Code == code {
			return Room{}, errRoomExists
		}
	}
	room := Room{ID: s.data.NextRoomID, Name: name, Code: code, CreatedAt: time.Now().UTC()}
	s.data.NextRoomID++
	s.data.Rooms = append(s.data.Rooms, room)
	if err := s.saveLocked(); err != nil {
		return Room{}, err
	}
	return room, nil
}

// --- messages ---

func (s *Store) MessagesForRoom(code string, limit int) ([]Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	found := false
	for _, r := range s.data.Rooms {
		if strings.EqualFold(r.Code, code) {
			found = true
			code = r.Code
			break
		}
	}
	if !found {
		return nil, errRoomNotFound
	}
	var out []Message
	for _, m := range s.data.Messages {
		if m.RoomCode == code {
			out = append(out, m)
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	if out == nil {
		out = []Message{}
	}
	return out, nil
}

func (s *Store) AddMessage(roomCode, username, content string) (Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	content = strings.TrimSpace(content)
	if content == "" {
		return Message{}, errors.New("message cannot be empty")
	}
	if len(content) > 1000 {
		return Message{}, errors.New("message is too long, keep it under 1000 characters")
	}
	var code string
	for _, r := range s.data.Rooms {
		if strings.EqualFold(r.Code, roomCode) {
			code = r.Code
			break
		}
	}
	if code == "" {
		return Message{}, errRoomNotFound
	}
	msg := Message{
		ID: s.data.NextMsgID, RoomCode: code, Username: username,
		Content: content, CreatedAt: time.Now().UTC(),
	}
	s.data.NextMsgID++
	s.data.Messages = append(s.data.Messages, msg)
	if err := s.saveLocked(); err != nil {
		return Message{}, err
	}
	return msg, nil
}

// dataFilePath picks where chat.json lives, from CHAT_DATA_FILE or next
// to the program. The file is created on first run.
func dataFilePath() string {
	if p := os.Getenv("CHAT_DATA_FILE"); p != "" {
		return p
	}
	return filepath.Join(".", "chat.json")
}
