package types

import (
	"sync"
	"testing"
)

// Requests add and signal stop channels of the same container at the same
// time: every channel is signalled once, and none is lost.
func TestStopChannelsConcurrent(t *testing.T) {
	co := &Container{}
	const n = 50
	chans := make([]chan struct{}, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		chans[i] = make(chan struct{}, 1)
		wg.Add(2)
		go func(ch chan struct{}) { defer wg.Done(); co.AddStopChannel(ch) }(chans[i])
		go func() { defer wg.Done(); co.SignalStop() }()
	}
	wg.Wait()
	co.SignalStop()
	for i, ch := range chans {
		select {
		case <-ch:
		default:
			t.Errorf("stop channel %d was never signalled", i)
		}
	}
}

func TestAttachChannelsConcurrent(t *testing.T) {
	co := &Container{}
	const n = 50
	chans := make([]chan struct{}, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		chans[i] = make(chan struct{}, 1)
		wg.Add(2)
		go func(ch chan struct{}) { defer wg.Done(); co.AddAttachChannel(ch) }(chans[i])
		go func() { defer wg.Done(); co.SignalDetach() }()
	}
	wg.Wait()
	co.SignalDetach()
	for i, ch := range chans {
		select {
		case <-ch:
		default:
			t.Errorf("attach channel %d was never signalled", i)
		}
	}
}

// A wait request checks for attached clients while an attach request adds
// and signals its channel.
func TestHasAttachChannelsConcurrent(t *testing.T) {
	co := &Container{}
	const n = 50
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			co.AddAttachChannel(make(chan struct{}, 1))
			co.SignalDetach()
		}()
		go func() { defer wg.Done(); co.HasAttachChannels() }()
	}
	wg.Wait()
	if co.HasAttachChannels() {
		t.Errorf("attach channels left after every client detached")
	}
}

// TestRemoveAttachChannel checks that the request that ends closes its own
// attach channel and leaves the others alone: signalling every channel of the
// container is for a stop, a kill or a remove, not for one client that
// disconnected. Closing matters because the readers of the channel, the
// watcher of a followed log stream for one, wait on it and would otherwise
// stay until the container ends.
func TestRemoveAttachChannel(t *testing.T) {
	co := &Container{ID: "abcdef0123456789"}
	leaving := make(chan struct{}, 1)
	staying := make(chan struct{}, 1)
	co.AddAttachChannel(leaving)
	co.AddAttachChannel(staying)

	co.RemoveAttachChannel(leaving)
	select {
	case <-leaving:
	default:
		t.Errorf("the channel of a request that ended was not closed")
	}
	if !co.HasAttachChannels() {
		t.Errorf("the attach of the remaining client was removed")
	}

	co.SignalDetach()
	select {
	case <-staying:
	default:
		t.Errorf("the attach of the remaining client was not signalled")
	}

	// a channel that has been signalled is already closed and gone, removing
	// it again must not close it a second time
	co.RemoveAttachChannel(staying)
	co.RemoveAttachChannel(leaving)
	if co.HasAttachChannels() {
		t.Errorf("attach channels left after every client detached")
	}
}
