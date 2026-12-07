package core

import "testing"

func TestBusPrefixAndDrop(t *testing.T) {
	b := NewBus()
	net, cancelNet := b.Subscribe("net.", 1)
	all, cancelAll := b.Subscribe("", 10)
	defer cancelAll()

	b.Publish(Event{Topic: "net.stall"})
	b.Publish(Event{Topic: "probe.slow"})
	b.Publish(Event{Topic: "net.stall"}) // net buffer (1) is full: dropped

	if e := <-net; e.Topic != "net.stall" {
		t.Errorf("net got %q", e.Topic)
	}
	select {
	case e := <-net:
		t.Errorf("net got unexpected %q", e.Topic)
	default:
	}
	if len(all) != 3 {
		t.Errorf("all got %d events, want 3", len(all))
	}
	if b.Dropped() != 1 {
		t.Errorf("dropped = %d, want 1", b.Dropped())
	}

	cancelNet()
	cancelNet() // second cancel is harmless
	if _, open := <-net; open {
		t.Error("channel still open after cancel")
	}
	b.Publish(Event{Topic: "net.stall"}) // must not panic on the closed subscription
}
