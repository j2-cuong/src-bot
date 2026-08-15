package botbehavior

import (
	"fmt"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsclock"
	"kiemthe/bot-platform/bot-runtime/gscombat"
	"kiemthe/bot-platform/bot-runtime/gsdialog"
	"kiemthe/bot-platform/bot-runtime/gsenhance"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gslifeskill"
	"kiemthe/bot-platform/bot-runtime/gsmove"
	"kiemthe/bot-platform/bot-runtime/gspk"
	"kiemthe/bot-platform/bot-runtime/gsrepair"
	"kiemthe/bot-platform/bot-runtime/gsshop"
	"kiemthe/bot-platform/bot-runtime/gsskill"
	"kiemthe/bot-platform/bot-runtime/gstrade"
)

// governedSender enforces process-wide lane budgets at the final outbound
// boundary, so retries and controller-internal follow-up packets cannot bypass
// the same limits used by their scheduler task.
type governedSender struct {
	inner     Sender
	governors *Governors
}

func (sender *governedSender) Send(packet []byte) error {
	if sender == nil || sender.inner == nil {
		return fmt.Errorf("sender unavailable")
	}
	if kind, governed := outboundGovernorKind(packet); governed &&
		!sender.governors.Allow(kind, time.Now()) {
		return fmt.Errorf("%w: %s governor", ErrSendThrottled, kind)
	}
	return sender.inner.Send(packet)
}

func (sender *governedSender) SentPackets() uint64 {
	if sender == nil {
		return 0
	}
	counter, ok := sender.inner.(SendCounter)
	if !ok {
		return 0
	}
	return counter.SentPackets()
}

func outboundGovernorKind(packet []byte) (GovernorKind, bool) {
	if len(packet) == 0 {
		return 0, false
	}
	return outboundProtocolGovernorKind(packet[0])
}

func outboundProtocolGovernorKind(protocol uint8) (GovernorKind, bool) {
	switch protocol {
	case gscombat.ProtocolCastC2S, gspk.ProtocolChangeFlagC2S:
		return GovernorCombat, true
	case gscombat.ProtocolAuraC2S, gsskill.ProtocolC2S:
		return GovernorProgression, true
	case gsmove.ProtocolWalk, gsmove.ProtocolRun, gsmove.ProtocolJump, gsmove.ProtocolRide:
		return GovernorMovement, true
	case gsdialog.ProtocolC2S, gsitem.ProtocolSelectUI:
		return GovernorDialog, true
	case gsitem.ProtocolSwitchItem, gsitem.ProtocolUseItem,
		gsshop.ProtocolBuyItem, gsshop.ProtocolShopExit,
		gslifeskill.ProtocolDoRecipe, gsrepair.ProtocolRepairItem,
		gsenhance.ProtocolApplyEnhance,
		gstrade.ProtocolC2S:
		return GovernorItem, true
	case protocolRequestNpc, gsclock.ProtocolRequest:
		return GovernorSnapshot, true
	default:
		return 0, false
	}
}

// OutboundPacketLane is shared by both process-wide and per-GS hard caps.
// Unknown/new gameplay protocols fail into Other; they never borrow combat or
// movement capacity until their wire contract and cost are classified.
func OutboundPacketLane(packet []byte) PacketLane {
	if len(packet) == 0 {
		return PacketLaneOther
	}
	return OutboundProtocolLane(packet[0])
}

func OutboundProtocolLane(protocol uint8) PacketLane {
	if kind, governed := outboundProtocolGovernorKind(protocol); governed {
		switch kind {
		case GovernorCombat:
			return PacketLaneCombat
		case GovernorMovement:
			return PacketLaneMovement
		}
	}
	return PacketLaneOther
}
