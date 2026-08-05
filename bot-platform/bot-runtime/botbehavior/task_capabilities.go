package botbehavior

import "strings"

// taskCapability is an allow-list entry supplied by runtime configuration.
// A capability never means that work is ready; the planner still needs an
// authoritative snapshot and a positive task-specific readiness check.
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
	default:
		return ""
	}
}

func (config Config) allowsTask(capability taskCapability) bool {
	switch capability {
	case taskCapabilityOnboard:
		return config.EnableOnboard
	case taskCapabilityOrganization:
		return config.EnableOrganization
	case taskCapabilityAutoEquip:
		return config.EnableAutoEquip
	case taskCapabilityCraftEquipment:
		return config.EnableCraft
	case taskCapabilityCraftShell:
		return config.EnableShellCraft
	case taskCapabilityShellTrade:
		return config.EnableShellTrade
	case taskCapabilityDailyResource:
		return config.EnableDailyPartyResource
	case taskCapabilityForge:
		return config.EnableForge
	case taskCapabilityCrystalExchange:
		return config.EnableCrystalExchange
	case taskCapabilityEnhanceTransfer:
		return config.EnableEnhanceTransfer
	case taskCapabilityRepair:
		return config.EnableRepair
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
	names := make([]string, 0, 7)
	if config.EnableTeam {
		names = append(names, "team_auto_accept")
	}
	if config.EnableMovement {
		names = append(names, "movement")
	}
	if config.EnableMount {
		names = append(names, "mount")
	}
	if config.EnableSpread {
		names = append(names, "spread")
	}
	if config.EnableFollowLeader {
		names = append(names, "follow_leader")
	}
	if config.EnableTeleportItem {
		names = append(names, "teleport_item")
	}
	if config.EnableItemGrant {
		names = append(names, "item_grant")
	}
	return strings.Join(names, ",")
}
