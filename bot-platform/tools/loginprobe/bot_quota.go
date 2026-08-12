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

func effectiveRuntimeBotQuota() (string, uint32, error) {
	quotaScope, licensedMaxBots, err := runtimeLicenseBotQuota()
	if err != nil {
		return "", 0, err
	}
	configuredMaxBots := runtimeFleetMaxActiveBots
	if configuredMaxBots < 0 || configuredMaxBots > int(licensedMaxBots) {
		return "", 0, fmt.Errorf("BOT_FLEET_MAX_ACTIVE_BOTS must be between 0 and %d", licensedMaxBots)
	}
	// The machine marker stores the configured policy. Zero must stay zero so a
	// live license ceiling change does not look like a conflicting fleet config.
	if err := ensureMachineBotCap(quotaScope, uint32(configuredMaxBots)); err != nil {
		return "", 0, err
	}
	maxBots := configuredMaxBots
	if maxBots == 0 {
		maxBots = int(licensedMaxBots)
	}
	return quotaScope, uint32(maxBots), nil
}

func acquireBotQuotaLease() (*botQuotaLease, error) {
	quotaScope, maxBots, err := effectiveRuntimeBotQuota()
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

func reserveBotQuotaLeases(count int) ([]*botQuotaLease, error) {
	if count < 0 {
		return nil, fmt.Errorf("bot quota reservation count cannot be negative")
	}
	leases := make([]*botQuotaLease, 0, count)
	for len(leases) < count {
		lease, err := acquireBotQuotaLease()
		if err != nil {
			_ = closeBotQuotaLeases(leases)
			return nil, err
		}
		leases = append(leases, lease)
	}
	return leases, nil
}

func closeBotQuotaLeases(leases []*botQuotaLease) error {
	var first error
	for _, lease := range leases {
		if err := lease.Close(); first == nil && err != nil {
			first = err
		}
	}
	return first
}

func (lease *botQuotaLease) Allowed() error {
	if lease == nil || lease.lease == nil {
		return licenseguard.ErrBotLimitExceeded
	}
	quotaScope, maxBots, err := effectiveRuntimeBotQuota()
	if err != nil {
		return err
	}
	if quotaScope != lease.quotaScope {
		return licenseguard.ErrLicenseChanged
	}
	if lease.slot >= maxBots {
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
