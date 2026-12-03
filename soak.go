package main

import (
	"context"
	"errors"
	"sync"
	"time"
)

// A bounded three-process soak exercises queries concurrently with alternating miners.
func soakNodes(urls []string, miner, bob, transaction string, duration, interval time.Duration, progress func(int, Block) error) (Block, int, error) {
	ctx, cancel := context.WithCancel(context.Background())
	var readers sync.WaitGroup
	failures := make(chan error, 4)
	for worker := 0; worker < 4; worker++ {
		readers.Add(1)
		go func(index int) {
			defer readers.Done()
			timer := time.NewTicker(20 * time.Millisecond)
			defer timer.Stop()
			paths := []string{"/status", "/accounts/" + miner, "/history/" + miner + "?limit=10", "/transactions/" + transaction}
			for {
				select {
				case <-ctx.Done():
					return
				case <-timer.C:
					var value any
					if err := requestPeer(urls[index%len(urls)]+paths[index], nil, &value); err != nil {
						select {
						case failures <- err:
						default:
						}
						return
					}
				}
			}
		}(worker)
	}
	defer func() { cancel(); readers.Wait() }()
	deadline := time.Now().Add(duration)
	cycles := 0
	var block Block
	nextProgress := time.Now()
	for time.Now().Before(deadline) {
		select {
		case err := <-failures:
			return block, cycles, err
		default:
		}
		if err := requestPeer(urls[cycles%len(urls)]+"/mine", map[string]string{"miner": miner}, &block); err != nil {
			return block, cycles, err
		}
		if err := await("soak convergence", func() bool { _, err := probeNodes(urls); return err == nil }); err != nil {
			return block, cycles, err
		}
		cycles++
		for _, url := range urls {
			var a, b Account
			if err := requestPeer(url+"/accounts/"+miner, nil, &a); err != nil {
				return block, cycles, err
			}
			if err := requestPeer(url+"/accounts/"+bob, nil, &b); err != nil {
				return block, cycles, err
			}
			if a.Balance != 138+int64(cycles)*BlockReward || b.Balance != 12 {
				return block, cycles, errors.New("soak balance mismatch")
			}
		}
		if progress != nil && !time.Now().Before(nextProgress) {
			if err := progress(cycles, block); err != nil {
				return block, cycles, err
			}
			nextProgress = time.Now().Add(time.Minute)
		}
		if interval > 0 {
			remaining := time.Until(deadline)
			if remaining > interval {
				remaining = interval
			}
			if remaining > 0 {
				select {
				case err := <-failures:
					return block, cycles, err
				case <-time.After(remaining):
				}
			}
		}
	}
	cancel()
	readers.Wait()
	select {
	case err := <-failures:
		return block, cycles, err
	default:
	}
	if progress != nil {
		if err := progress(cycles, block); err != nil {
			return block, cycles, err
		}
	}
	return block, cycles, nil
}
