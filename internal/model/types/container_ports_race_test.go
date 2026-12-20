package types

import (
	"sync"
	"testing"
)

// TestConcurrentPortMapping covers the requests that list or inspect a
// container while it is being started: iterating the ports of a container
// while MapPort maps a port of that same container is a fatal runtime error,
// which no recovery in the api server can catch.
func TestConcurrentPortMapping(t *testing.T) {
	co := &Container{
		ID:           "abcdef0123456789",
		ShortID:      "abcdef012345",
		ExposedPorts: map[string]interface{}{"8080/tcp": nil},
	}

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 1; i < 5000; i++ {
			co.MapPort(i, i)
		}
		close(done)
	}()
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			default:
				co.GetServicePorts()
				co.GetMappedPorts()
				co.GetContainerTCPPorts()
			}
		}
	}()
	wg.Wait()
}

// TestConcurrentNetworkConnect covers the same for the networks of a
// container, which a connect or disconnect request changes while a list
// request reads them.
func TestConcurrentNetworkConnect(t *testing.T) {
	co := &Container{ID: "abcdef0123456789", ShortID: "abcdef012345"}

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 5000; i++ {
			id := networkID(i)
			co.ConnectNetwork(id)
			if err := co.DisconnectNetwork(id); err != nil {
				t.Errorf("unexpected error disconnecting %s: %s", id, err)
				return
			}
		}
		close(done)
	}()
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			default:
				co.GetNetworks()
				co.HasNetwork("net-1")
			}
		}
	}()
	wg.Wait()
}

func networkID(i int) string {
	if i%2 == 0 {
		return "net-even"
	}
	return "net-odd"
}
