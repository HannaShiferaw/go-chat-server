CREATE TABLE IF NOT EXISTS rooms (
    id SERIAL PRIMARY KEY,
    name VARCHAR(100) NOT NULL,
    code VARCHAR(12) NOT NULL UNIQUE,
    created_at TIMESTAMP NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS messages (
    id SERIAL PRIMARY KEY,
    room_id INTEGER NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
    username VARCHAR(50) NOT NULL,
    content TEXT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT NOW()
);

INSERT INTO rooms (name, code) VALUES
    ('General', 'GENERAL'),
    ('Support', 'SUPPORT')
ON CONFLICT (code) DO NOTHING;

INSERT INTO messages (room_id, username, content)
SELECT id, 'System', 'Welcome to the room!' FROM rooms WHERE code = 'GENERAL'
ON CONFLICT DO NOTHING;

INSERT INTO messages (room_id, username, content)
SELECT id, 'System', 'Welcome to support!' FROM rooms WHERE code = 'SUPPORT'
ON CONFLICT DO NOTHING;
