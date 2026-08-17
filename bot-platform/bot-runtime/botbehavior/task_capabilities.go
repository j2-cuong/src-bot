package botbehavior

import "strings"

// taskCapability identifies a task implemented by the runtime. Implemented
// tasks are always registered; snapshots and task state decide readiness.
type taskCapability uint8

const (
	taskCapabilityOnboard taskCapability = iota + 1
	taskCapabilityOrganization
	taskCapabilityAutoEquip
	taskCapabilityCraftEquipment
	taskCapabilityCraftShell
	taskCapabilityShellTrade
	taskCapabilityDailyResource
	taskCapabilityForge
	taskCapabilityCrystalExchange
	taskCapabilityEnhanceTransfer
	taskCapabilityRepair
	// taskCapabilityMantle là bước phi phong ở cuối chu kỳ vật phẩm định kỳ.
	taskCapabilityMantle
)

func (capability taskCapability) String() string {
	switch capability {
	case taskCapabilityOnboard:
		return "onboard"
	case taskCapabilityOrganization:
		return "organization"
	case taskCapabilityAutoEquip:
		return "auto_equip"
	case taskCapabilityCraftEquipment:
		return "craft_equipment"
	case taskCapabilityCraftShell:
		return "craft_shell"
	case taskCapabilityShellTrade:
		return "shell_trade"
	case taskCapabilityDailyResource:
		return "daily_resource"
	case taskCapabilityForge:
		return "forge"
	case taskCapabilityCrystalExchange:
		return "crystal_exchange"
	case taskCapabilityEnhanceTransfer:
		return "enhance_transfer"
	case taskCapabilityRepair:
		return "repair"
	case taskCapabilityMantle:
		return "mantle"
	default:
		return ""
	}
}

func (config Config) allowsTask(capability taskCapability) bool {
	switch capability {
	case taskCapabilityOnboard,
		taskCapabilityOrganization,
		taskCapabilityAutoEquip,
		taskCapabilityCraftEquipment,
		taskCapabilityCraftShell,
		taskCapabilityShellTrade,
		taskCapabilityDailyResource,
		taskCapabilityForge,
		taskCapabilityCrystalExchange,
		taskCapabilityEnhanceTransfer,
		taskCapabilityRepair,
		taskCapabilityMantle:
		return true
	default:
		return false
	}
}

func (config Config) taskCapabilityNames() string {
	capabilities := [...]taskCapability{
		taskCapabilityOnboard,
		taskCapabilityOrganization,
		taskCapabilityAutoEquip,
		taskCapabilityCraftEquipment,
		taskCapabilityCraftShell,
		taskCapabilityShellTrade,
		taskCapabilityDailyResource,
		taskCapabilityForge,
		taskCapabilityCrystalExchange,
		taskCapabilityEnhanceTransfer,
		taskCapabilityRepair,
		taskCapabilityMantle,
	}
	names := make([]string, 0, len(capabilities))
	for _, capability := range capabilities {
		if config.allowsTask(capability) {
			names = append(names, capability.String())
		}
	}
	return strings.Join(names, ",")
}

func (config Config) continuousCapabilityNames() string {
	return strings.Join([]string{
		"team_auto_accept",
		"movement",
		"mount",
		"spread",
		"follow_leader",
		"teleport_item",
		"item_grant",
	}, ",")
}
