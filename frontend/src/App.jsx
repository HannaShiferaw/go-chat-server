import { useEffect, useMemo, useRef, useState } from 'react'

const API_URL = import.meta.env.VITE_API_URL || 'http://localhost:8080'

function App() {
  const [username, setUsername] = useState('')
  const [roomCode, setRoomCode] = useState('GENERAL')
  const [rooms, setRooms] = useState([])
  const [messages, setMessages] = useState([])
  const [draft, setDraft] = useState('')
  const [connected, setConnected] = useState(false)
  const socketRef = useRef(null)

  const roomOptions = useMemo(() => rooms.map((room) => room.code), [rooms])

  const fetchRooms = async () => {
    const res = await fetch(`${API_URL}/api/rooms`)
    const data = await res.json()
    setRooms(data)
  }

  const fetchMessages = async (code) => {
    const res = await fetch(`${API_URL}/api/rooms/messages?room=${encodeURIComponent(code)}`)
    const data = await res.json()
    setMessages(data)
  }

  useEffect(() => {
    fetchRooms()
  }, [])

  useEffect(() => {
    if (!roomCode || !username) return

    const socket = new WebSocket(`${API_URL.replace('http', 'ws')}/ws?room=${encodeURIComponent(roomCode)}&user=${encodeURIComponent(username)}`)
    socketRef.current = socket

    socket.onopen = () => setConnected(true)
    socket.onclose = () => setConnected(false)
    socket.onmessage = (event) => {
      const msg = JSON.parse(event.data)
      setMessages((current) => [...current, msg])
    }

    fetchMessages(roomCode)

    return () => socket.close()
  }, [roomCode, username])

  const handleJoin = async () => {
    if (!username.trim()) {
      alert('Enter a username before joining.')
      return
    }

    await fetchRooms()
    if (!rooms.some((room) => room.code.toUpperCase() === roomCode.toUpperCase())) {
      alert('Room not found.')
      return
    }

    setRoomCode(roomCode.toUpperCase())
    await fetchMessages(roomCode.toUpperCase())
  }

  const sendMessage = async () => {
    if (!draft.trim() || !username.trim() || !roomCode.trim()) return

    const payload = {
      room_code: roomCode,
      username,
      content: draft.trim(),
    }

    await fetch(`${API_URL}/api/messages`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    })

    setDraft('')
  }

  return (
    <div className="app-shell">
      <aside className="sidebar">
        <h2>Rooms</h2>
        {rooms.map((room) => (
          <button
            key={room.id}
            className={room.code === roomCode ? 'room active' : 'room'}
            onClick={() => setRoomCode(room.code)}
          >
            {room.name} ({room.code})
          </button>
        ))}
      </aside>

      <main className="chat-panel">
        <header className="topbar">
          <div>
            <strong>{roomCode}</strong>
            <span className={connected ? 'status online' : 'status offline'}>
              {connected ? 'Live' : 'Offline'}
            </span>
          </div>
          <div className="controls">
            <input
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              placeholder="Username"
            />
            <input
              value={roomCode}
              onChange={(e) => setRoomCode(e.target.value.toUpperCase())}
              placeholder="Room code"
            />
            <button onClick={handleJoin}>Join</button>
          </div>
        </header>

        <div className="messages">
          {messages.map((msg, idx) => (
            <div className="message" key={`${msg.id ?? idx}-${msg.created_at ?? idx}`}>
              <div className="meta">
                <span className="user">{msg.username}</span>
                <span>{new Date(msg.created_at).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}</span>
              </div>
              <div>{msg.content}</div>
            </div>
          ))}
        </div>

        <div className="composer">
          <input
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            placeholder="Type your message"
            onKeyDown={(e) => {
              if (e.key === 'Enter') sendMessage()
            }}
          />
          <button onClick={sendMessage}>Send</button>
        </div>
      </main>
    </div>
  )
}

export default App
