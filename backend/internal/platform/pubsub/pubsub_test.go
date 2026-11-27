package pubsub

import (
	"context"
	"testing"
	"time"

	"boilerplate/internal/platform/redisx"
)

func TestHubLocalDelivery(t *testing.T) {
	rc, _ := redisx.New("")
	h := NewHub(rc)
	a, cancelA := h.Subscribe("ch")
	b, cancelB := h.Subscribe("ch")
	other, cancelOther := h.Subscribe("other")
	defer cancelB()
	defer cancelOther()

	h.Publish(context.Background(), "ch", []byte("hello"))
	for _, ch := range []<-chan []byte{a, b} {
		select {
		case msg := <-ch:
			if string(msg) != "hello" {
				t.Fatalf("got %s", msg)
			}
		case <-time.After(time.Second):
			t.Fatal("no delivery")
		}
	}
	select {
	case <-other:
		t.Fatal("wrong channel received the message")
	default:
	}
	cancelA()
	cancelA() // idempotent
	h.Publish(context.Background(), "ch", []byte("again"))
	select {
	case <-a:
		t.Fatal("unsubscribed channel received a message")
	case <-b:
	case <-time.After(time.Second):
		t.Fatal("remaining subscriber missed the message")
	}
}

func TestHubDropsForSlowSubscriber(t *testing.T) {
	rc, _ := redisx.New("")
	h := NewHub(rc)
	_, cancel := h.Subscribe("ch")
	defer cancel()
	done := make(chan struct{})
	go func() {
		for i := 0; i < 1000; i++ {
			h.Publish(context.Background(), "ch", []byte("x"))
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("publisher blocked on a slow subscriber")
	}
}
