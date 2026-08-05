package botbehavior

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gschar"
	"kiemthe/bot-platform/bot-runtime/gsenhance"
	"kiemthe/bot-platform/bot-runtime/gsequip"
	"kiemthe/bot-platform/bot-runtime/gsitem"
)

// botTaskSnapshot is the shared planner input. Item work is only its first
// consumer; future combat, loot, quest, and social tasks can add fields here
// without inventing another login-state cache or reading zero values as facts.
type botTaskSnapshot struct {
	CapturedAt   time.Time
	LoginReady   bool
	Character    gschar.State
	Items        []gsitem.Item
	Inventory    taskInventorySnapshot
	LifeSkill    taskLifeSkillSnapshot
	Team         taskTeamSnapshot
	Organization taskOrganizationSnapshot
	World        taskWorldSnapshot

	TaskCapabilities       string
	ContinuousCapabilities string
}

type taskInventorySnapshot struct {
	Known             bool
	WornItems         []taskWornItemSnapshot
	WornRequiredLevel uint8
	MinEnhance        uint8
	MaxEnhance        uint8
	Crystals          [gsenhance.MaxCrystalLevel + 1]uint64
	UnboundSoulStones int
	UnboundShells     int
	DamagedWornItems  int
}

type taskLifeSkillSnapshot struct {
	Known bool
}

type taskWornItemSnapshot struct {
	ID            uint32
	Room          uint8
	Template      gsitem.Template
	RequiredLevel uint8
	Enhance       uint8
	Durability    uint16
	MaxDurability uint16
}

type taskTeamSnapshot struct {
	ID          uint32
	LeaderID    uint32
	InTeam      bool
	Known       bool
	MemberNames []string
}

type taskOrganizationSnapshot struct {
	Enabled         bool
	MembershipKnown bool
	Pending         bool
	PendingReason   string
	Capabilities    string
	KinID           uint32
	KinMembers      []string
	TongID          uint32
	TongKins        []string
}

type taskWorldSnapshot struct {
	MapID   int32
	MapName string
	SafeMap bool
}

func (b *Bot) captureTaskSnapshot(now time.Time) botTaskSnapshot {
	snapshot := botTaskSnapshot{CapturedAt: now}
	if b == nil {
		return snapshot
	}
	if b.items != nil {
		snapshot.LoginReady = b.items.loginReady
	}
	// GameServer emits PLAYER_LOGIN_END only after loading items, life skills,
	// and recipes. This marker also makes an empty inventory authoritative.
	snapshot.Inventory.Known = snapshot.LoginReady
	snapshot.LifeSkill.Known = snapshot.LoginReady
	if b.character != nil {
		snapshot.Character = b.character.State()
	}
	if b.inventory != nil {
		snapshot.Items = b.inventory.Snapshot()
		inventoryKnown := snapshot.Inventory.Known
		snapshot.Inventory = summarizeTaskInventory(snapshot.Items)
		snapshot.Inventory.Known = inventoryKnown
	}
	if b.team != nil {
		snapshot.Team = taskTeamSnapshot{
			ID:          b.team.TeamID(),
			LeaderID:    b.team.LeaderID(),
			InTeam:      b.team.InTeam(),
			Known:       b.team.SnapshotKnown(),
			MemberNames: b.team.MemberNames(),
		}
	}
	if b.world != nil {
		snapshot.World = taskWorldSnapshot{
			MapID:   b.world.MapTemplateID(),
			MapName: b.world.MapName(),
			SafeMap: b.itemWorkflowSafeMap(),
		}
	}
	snapshot.Organization = b.captureOrganizationTaskSnapshot(now)
	snapshot.TaskCapabilities = b.config.taskCapabilityNames()
	snapshot.ContinuousCapabilities = b.config.continuousCapabilityNames()
	return snapshot
}

func summarizeTaskInventory(items []gsitem.Item) taskInventorySnapshot {
	snapshot := taskInventorySnapshot{}
	hasEnhance := false
	for _, item := range items {
		count := uint64(item.Count)
		if count == 0 {
			count = 1
		}
		if item.Room == gsitem.RoomEquip && gsitem.IsEquipGenre(item.Template.Genre) &&
			item.HasSyncFields(gsitem.SyncEquipmentFields) {
			requiredLevel := uint8(0)
			if requirement, ok := gsequip.Lookup(item.Template.Genre, item.Template.Detail,
				item.Template.Particular, item.Template.Level); ok {
				requiredLevel = requirement.Level
				if requiredLevel > snapshot.WornRequiredLevel {
					snapshot.WornRequiredLevel = requiredLevel
				}
			}
			snapshot.WornItems = append(snapshot.WornItems, taskWornItemSnapshot{
				ID:            item.ID,
				Room:          item.Room,
				Template:      item.Template,
				RequiredLevel: requiredLevel,
				Enhance:       item.Enhance,
				Durability:    item.Durability,
				MaxDurability: item.MaxDurability,
			})
			if !hasEnhance || item.Enhance < snapshot.MinEnhance {
				snapshot.MinEnhance = item.Enhance
			}
			hasEnhance = true
			if item.Enhance > snapshot.MaxEnhance {
				snapshot.MaxEnhance = item.Enhance
			}
			if isRepairEquipment(item) &&
				(item.Durability < item.MaxDurability || item.MaxDurability < repairDurabilityMax) {
				snapshot.DamagedWornItems++
			}
		}
		if gsitem.IsBagRoom(item.Room) && item.HasSyncFields(gsitem.SyncCraftFields) {
			if item.Template.Genre == gsenhance.CrystalGenre &&
				item.Template.Detail == gsenhance.CrystalDetail &&
				item.Template.Particular == gsenhance.CrystalParticular &&
				item.Template.Level >= gsenhance.MinCrystalLevel &&
				item.Template.Level <= gsenhance.MaxCrystalLevel {
				snapshot.Crystals[item.Template.Level] += count
			}
			if !item.Bound && isShellTemplate(item.Template) {
				snapshot.UnboundShells += int(count)
			}
		}
	}
	snapshot.UnboundSoulStones = countTemplate(items, soulStoneTemplate, true)
	return snapshot
}

func (b *Bot) captureOrganizationTaskSnapshot(now time.Time) taskOrganizationSnapshot {
	snapshot := taskOrganizationSnapshot{}
	if b == nil || b.organizer == nil {
		return snapshot
	}
	snapshot.Enabled = b.organizer.Active()
	snapshot.MembershipKnown = b.organizer.MembershipKnown()
	snapshot.Pending, snapshot.PendingReason = b.organizer.TaskPending(now)
	if b.organizer.coordinator != nil {
		config := b.organizer.coordinator.Config()
		capabilities := make([]string, 0, 8)
		if config.TeamEnabled {
			capabilities = append(capabilities, "team")
		}
		if config.CreateEnabled {
			capabilities = append(capabilities, "create")
		}
		if config.InviteEnabled {
			capabilities = append(capabilities, "invite")
		}
		if config.PromotionEnabled {
			capabilities = append(capabilities, "promote")
		}
		if config.OfficeEnabled {
			capabilities = append(capabilities, "office")
		}
		if config.TravelEnabled {
			capabilities = append(capabilities, "travel")
		}
		if config.CashGrantEnabled {
			capabilities = append(capabilities, "cash_grant")
		}
		if config.FriendshipEnabled {
			capabilities = append(capabilities, "friendship")
		}
		snapshot.Capabilities = strings.Join(capabilities, ",")
	}
	if b.organizer.hasKinState {
		snapshot.KinID = uint32(b.organizer.kinState.KinID)
		snapshot.TongID = uint32(b.organizer.kinState.TongID)
	}
	if b.organizer.kinRoster != nil {
		for _, member := range b.organizer.kinRoster.Members {
			snapshot.KinMembers = append(snapshot.KinMembers, member.Name)
		}
	}
	if b.organizer.tongKins != nil {
		for _, kin := range b.organizer.tongKins.Kins {
			if !kin.Deleted {
				snapshot.TongKins = append(snapshot.TongKins, kin.Name)
			}
		}
	}
	return snapshot
}

func (b *Bot) logLoginTaskSnapshot(now time.Time) {
	if b == nil || b.log == nil {
		return
	}
	snapshot := b.captureTaskSnapshot(now)
	b.log.Event("LOGIN_TASK_SNAPSHOT",
		"level", snapshot.Character.Level,
		"level_known", snapshot.Character.HasLevel,
		"gather_point", snapshot.Character.GatherPoint,
		"gather_point_known", snapshot.Character.HasGatherPoint,
		"make_point", snapshot.Character.MakePoint,
		"make_point_known", snapshot.Character.HasMakePoint,
		"cash", snapshot.Character.Cash,
		"inventory_known", snapshot.Inventory.Known,
		"worn_items", len(snapshot.Inventory.WornItems),
		"worn_detail", formatWornItems(snapshot.Inventory.WornItems),
		"worn_required_level", snapshot.Inventory.WornRequiredLevel,
		"min_enhance", snapshot.Inventory.MinEnhance,
		"max_enhance", snapshot.Inventory.MaxEnhance,
		"crystals", formatCrystalCounts(snapshot.Inventory.Crystals),
		"unbound_soul_stones", snapshot.Inventory.UnboundSoulStones,
		"unbound_shells", snapshot.Inventory.UnboundShells,
		"damaged_worn_items", snapshot.Inventory.DamagedWornItems,
		"life_skill_known", snapshot.LifeSkill.Known,
		"team_id", snapshot.Team.ID,
		"team_leader_id", snapshot.Team.LeaderID,
		"team_known", snapshot.Team.Known,
		"in_team", snapshot.Team.InTeam,
		"team_members", len(snapshot.Team.MemberNames),
		"team_member_names", strings.Join(snapshot.Team.MemberNames, ","),
		"organization_enabled", snapshot.Organization.Enabled,
		"organization_known", snapshot.Organization.MembershipKnown,
		"organization_pending", snapshot.Organization.Pending,
		"organization_pending_reason", snapshot.Organization.PendingReason,
		"organization_capabilities", snapshot.Organization.Capabilities,
		"kin_id", snapshot.Organization.KinID,
		"kin_members", len(snapshot.Organization.KinMembers),
		"kin_member_names", strings.Join(snapshot.Organization.KinMembers, ","),
		"tong_id", snapshot.Organization.TongID,
		"tong_kins", len(snapshot.Organization.TongKins),
		"tong_kin_names", strings.Join(snapshot.Organization.TongKins, ","),
		"map_id", snapshot.World.MapID,
		"map", snapshot.World.MapName,
		"safe_map", snapshot.World.SafeMap,
		"task_capabilities", snapshot.TaskCapabilities,
		"continuous_capabilities", snapshot.ContinuousCapabilities)
}

func formatWornItems(items []taskWornItemSnapshot) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, fmt.Sprintf("%d:%d/%d/%d/%d:req%d:+%d:dur%d/%d",
			item.ID, item.Template.Genre, item.Template.Detail, item.Template.Particular,
			item.Template.Level, item.RequiredLevel, item.Enhance,
			item.Durability, item.MaxDurability))
	}
	return strings.Join(parts, ",")
}

func formatCrystalCounts(counts [gsenhance.MaxCrystalLevel + 1]uint64) string {
	parts := make([]string, 0, gsenhance.MaxCrystalLevel)
	for level := uint8(1); level <= gsenhance.MaxCrystalLevel; level++ {
		if counts[level] == 0 {
			continue
		}
		parts = append(parts, strconv.Itoa(int(level))+":"+strconv.FormatUint(counts[level], 10))
	}
	return strings.Join(parts, ",")
}
