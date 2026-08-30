package main

import (
	"fmt"
	"os"
	"strconv"
	"sync"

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
	if configuredMaxBots < 0 {
		return "", 0, fmt.Errorf("--fleet-max-active-bots must not be negative")
	}
	// The machine marker stores the configured policy. Zero must stay zero so a
	// live license ceiling change does not look like a conflicting fleet config.
	if err := ensureMachineBotCap(quotaScope, uint32(configuredMaxBots)); err != nil {
		return "", 0, err
	}
	// XIN NHIỀU HƠN KEY THÌ HẠ XUỐNG ĐÚNG TRẦN CỦA KEY, KHÔNG TỪ CHỐI CHẠY.
	//
	// Người khởi động (AutoStart, supervisor, hay gõ tay) chỉ nói NGUYỆN VỌNG.
	// Quyết định là của chỗ này, vì chỉ chỗ này đọc được license. Bản trước trả
	// lỗi và tiến trình thoát với exit code 2, nên một con số gõ nhầm trong
	// loginprobe.env giết cả hạm đội thay vì cho nó chạy ở mức hợp lệ.
	//
	// Hạ xuống KHÔNG phải là nới lỏng: trần trả về ở đây luôn <= trần của key,
	// và mỗi suất bot còn phải qua runtimeLicenseAllowsBotSlot — chốt đó đối
	// chiếu chỉ số suất với trần ĐỌC TỪ LICENSE chứ không phải với con số cấu
	// hình, nên không đường nào vượt được key.
	maxBots := configuredMaxBots
	if maxBots == 0 || maxBots > int(licensedMaxBots) {
		if maxBots > int(licensedMaxBots) {
			announceFleetClamp(uint32(configuredMaxBots), licensedMaxBots)
		}
		maxBots = int(licensedMaxBots)
	}
	return quotaScope, uint32(maxBots), nil
}

// fleetClampNotice giữ nhịp cho cảnh báo hạ trần.
//
// effectiveRuntimeBotQuota chạy trên mỗi lần xin suất bot, nên in thẳng ra là
// ngập log. Chỉ in lại khi cặp (xin, được cấp) thay đổi — tức khi người vận
// hành sửa cấu hình hoặc khi key đổi hạng.
var fleetClampNotice struct {
	sync.Mutex
	requested uint32
	licensed  uint32
	announced bool
}

// announceFleetClamp báo cho lớp gọi biết số bot đã bị hạ xuống trần của key.
//
// Ghi ra STDERR có chủ ý. installConsoleFilter lọc stdout, nên một cảnh báo đặt
// ở stdout có thể bị nuốt mất; stderr không đi qua bộ lọc đó. Đây cũng là kênh
// mà ScriptRunner của AutoStart đang đọc (RedirectStandardError = true), nên
// dòng này hiện thẳng trong nhật ký của AutoStart.
//
// Định dạng key=value một dòng để lớp trên grep được mà không phải đọc văn xuôi.
func announceFleetClamp(requested, licensed uint32) {
	fleetClampNotice.Lock()
	defer fleetClampNotice.Unlock()
	if fleetClampNotice.announced &&
		fleetClampNotice.requested == requested && fleetClampNotice.licensed == licensed {
		return
	}
	fleetClampNotice.requested = requested
	fleetClampNotice.licensed = licensed
	fleetClampNotice.announced = true
	fmt.Fprintf(os.Stderr,
		"LICENSE_FLEET_CLAMPED requested=%d licensed=%d effective=%d source=%s reason=%q\n",
		requested, licensed, licensed, "BOT_FLEET_MAX_ACTIVE_BOTS",
		"so bot yeu cau vuot tran cua key; ha xuong dung tran cua key")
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
