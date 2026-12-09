I wanted a chat app I could actually run and use, so I built this one. You make an account, log in, pick a room or make a new one, and chat. Messages arrive live while you are in the room, and they are still there when you come back later because they are saved in a file on the server.

It runs with just Go, nothing else to install, no database to set up. Start it with go run, open it in your browser, register, and start chatting. The live updates use server-sent events, which are plain HTTP, so there is no extra chat library to download.

Two rooms are there from the start, General and Support. Your password is stored as a salted hash, never as plain text, and the server only accepts logins from people with a real account. This is a small demo chat, not a big production system, but it is a real one you can run.
