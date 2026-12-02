package main

import (
	"errors"
	"time"
)

const MaxFutureDrift = 2 * time.Minute

// Wall-clock admission policy is separate from deterministic history replay.
func checkFutureTimestamp(timestamp int64, now time.Time) error {
	if timestamp < 0 {
		return errors.New("negative timestamp")
	}
	current := now.Unix()
	if timestamp > current && timestamp-current > int64(MaxFutureDrift/time.Second) {
		return errors.New("timestamp exceeds local clock by more than two minutes")
	}
	return nil
}
