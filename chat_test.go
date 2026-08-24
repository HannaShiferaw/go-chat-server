package main

import "testing"

func TestHubBroadcastMessage(t *testing.T) {
    hub := newHub()

    alice := &Client{send: make(chan Message, 10)}
    bob := &Client{send: make(chan Message, 10)}

    hub.clients[alice] = true
    hub.clients[bob] = true

    msg := Message{Username: "alice", Text: "hello", Time: "2024-01-01T00:00:00Z"}
    hub.broadcastMessage(msg)

    select {
    case received := <-alice.send:
        if received.Text != msg.Text || received.Username != msg.Username {
            t.Fatalf("alice got wrong message: %#v", received)
        }
    default:
        t.Fatal("alice did not receive the broadcast")
    }

    select {
    case received := <-bob.send:
        if received.Text != msg.Text || received.Username != msg.Username {
            t.Fatalf("bob got wrong message: %#v", received)
        }
    default:
        t.Fatal("bob did not receive the broadcast")
    }
}
