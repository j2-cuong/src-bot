package main

import (
	"fmt"
	"strconv"

	"kiemthe/bot-platform/bot-runtime/licenseguard"
)

type botQuotaLease struct {
	quotaScope string
	slot       uint32
	lease      *processLease
}

func acquireBotQuotaLease() (*botQuotaLease, error) {
	quotaScope, maxBots, err := runtimeLicenseBotQuota()
	if err != nil {
		return nil, err
	}
	if quotaScope == "" || maxBots == 0 {
		return nil, licenseguard.ErrBotLimitExceeded
	}
	scope := "machine-bot-quota:" + quotaScope
	for slot := uint32(0); slot < maxBots; slot++ {
		lease, acquired, leaseErr := acquireProcessLease(scope, "slot:"+strconv.FormatUint(uint64(slot), 10))
		if leaseErr != nil {
			return nil, fmt.Errorf("acquire licensed bot slot %d: %w", slot, leaseErr)
		}
		if !acquired {
			continue
		}
		result := &botQuotaLease{quotaScope: quotaScope, slot: slot, lease: lease}
		if checkErr := result.Allowed(); checkErr != nil {
			_ = result.Close()
			return nil, checkErr
		}
		return result, nil
	}
	return nil, licenseguard.ErrBotLimitExceeded
}

func (lease *botQuotaLease) Allowed() error {
	if lease == nil || lease.lease == nil {
		return licenseguard.ErrBotLimitExceeded
	}
	return runtimeLicenseAllowsBotSlot(lease.quotaScope, lease.slot)
}

func (lease *botQuotaLease) Close() error {
	if lease == nil || lease.lease == nil {
		return nil
	}
	current := lease.lease
	lease.lease = nil
	return current.Close()
}
