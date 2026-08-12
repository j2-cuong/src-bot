//go:build !windows

package main

import (
	"errors"
	"fmt"
	"sync"
)

type machineBotCapMarker struct {
	scope   string
	maxBots uint32
}

var (
	machineBotCapMu     sync.Mutex
	machineBotCapActive *machineBotCapMarker
)

func ensureMachineBotCap(scope string, maxBots uint32) error {
	if scope == "" || maxBots > 960 {
		return errors.New("machine bot cap identity is invalid")
	}
	machineBotCapMu.Lock()
	defer machineBotCapMu.Unlock()
	if machineBotCapActive != nil &&
		(machineBotCapActive.scope != scope || machineBotCapActive.maxBots != maxBots) {
		return fmt.Errorf("machine bot cap changed from %s/%d to %s/%d",
			machineBotCapActive.scope, machineBotCapActive.maxBots, scope, maxBots)
	}
	machineBotCapActive = &machineBotCapMarker{scope: scope, maxBots: maxBots}
	return nil
}

func closeMachineBotCap() {
	machineBotCapMu.Lock()
	machineBotCapActive = nil
	machineBotCapMu.Unlock()
}
