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
